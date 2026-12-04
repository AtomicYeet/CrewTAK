package user

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"html"
	"net/http"
	"net/mail"
	"path/filepath"
	"strings"
	"time"

	"donetick.com/core/config"
	auth "donetick.com/core/internal/auth"
	"donetick.com/core/internal/auth/apple"
	cModel "donetick.com/core/internal/circle/model"
	cRepo "donetick.com/core/internal/circle/repo"
	"donetick.com/core/internal/email"
	"donetick.com/core/internal/mfa"
	nModel "donetick.com/core/internal/notifier/model"
	storage "donetick.com/core/internal/storage"
	storageRepo "donetick.com/core/internal/storage/repo"
	uModel "donetick.com/core/internal/user/model"
	uRepo "donetick.com/core/internal/user/repo"
	"donetick.com/core/internal/utils"
	"donetick.com/core/logging"
	jwt "github.com/appleboy/gin-jwt/v2"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	limiter "github.com/ulule/limiter/v3"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/oauth2/v1"
	"google.golang.org/api/option"
)

type Handler struct {
	userRepo               *uRepo.UserRepository
	circleRepo             *cRepo.CircleRepository
	jwtAuth                *jwt.GinJWTMiddleware
	tokenService           *auth.TokenService
	email                  email.Sender
	identityProvider       *auth.IdentityProvider
	isDonetickDotCom       bool
	IsUserCreationDisabled bool
	DonetickCloudConfig    config.DonetickCloudConfig
	storage                storage.Storage
	storageRepo            *storageRepo.StorageRepository
	signer                 storage.URLSigner
	deletionService        *DeletionService
	appleService           *apple.AppleService
	mfaService             *mfa.MFAService
	maxSubaccounts         int
	plusMaxSubaccounts     int
	oauth2Config           config.OAuth2Config
	singleCircleInstance   bool
}

func NewHandler(ur *uRepo.UserRepository, cr *cRepo.CircleRepository,
	jwtAuth *jwt.GinJWTMiddleware, tokenService *auth.TokenService,
	email email.Sender,
	idp *auth.IdentityProvider, storage storage.Storage,
	signer storage.URLSigner, storageRepo *storageRepo.StorageRepository,
	appleService *apple.AppleService,
	deletionService *DeletionService, mfaService *mfa.MFAService, config *config.Config) *Handler {
	return &Handler{
		userRepo:               ur,
		circleRepo:             cr,
		jwtAuth:                jwtAuth,
		tokenService:           tokenService,
		email:                  email,
		identityProvider:       idp,
		isDonetickDotCom:       config.IsDoneTickDotCom,
		IsUserCreationDisabled: config.IsUserCreationDisabled,
		DonetickCloudConfig:    config.DonetickCloudConfig,
		storage:                storage,
		storageRepo:            storageRepo,
		signer:                 signer,
		deletionService:        deletionService,
		appleService:           appleService,
		mfaService:             mfaService,
		maxSubaccounts:         config.FeatureLimits.MaxSubaccounts,
		plusMaxSubaccounts:     config.FeatureLimits.PlusMaxSubaccounts,
		oauth2Config:           config.OAuth2Config,
		singleCircleInstance:   config.SingleCircleInstance,
	}
}

func (h *Handler) GetAllUsers() gin.HandlerFunc {
	return func(c *gin.Context) {
		currentUser, ok := auth.CurrentUser(c)
		if !ok {
			c.JSON(http.StatusUnauthorized, gin.H{
				"error": "User not authenticated",
			})
			return
		}

		users, err := h.userRepo.GetAllUsers(c, currentUser.CircleID)
		if err != nil {
			c.JSON(500, gin.H{
				"error": "Error getting users",
			})
			return
		}

		for i := range users {
			users[i].Image = h.signer.SignIfLocal(users[i].Image)
		}

		c.JSON(200, gin.H{
			"res": users,
		})
	}
}

// isFirstAccount reports whether the database has no users yet, so a fresh
// CrewTAK install can still create its owner account with signup disabled.
func (h *Handler) isFirstAccount(c *gin.Context) bool {
	n, err := h.userRepo.CountUsers(c)
	return err == nil && n == 0
}

func (h *Handler) signUp(c *gin.Context) {
	if h.IsUserCreationDisabled && !h.isFirstAccount(c) {
		c.JSON(403, gin.H{
			"error": "User creation is disabled",
		})
		return
	}

	type SignUpReq struct {
		Username    string `json:"username" binding:"required,min=4,max=20"`
		Password    string `json:"password" binding:"required,min=8,max=64"`
		Email       string `json:"email" binding:"required,email"`
		DisplayName string `json:"displayName"`
	}
	var signupReq SignUpReq
	if err := c.BindJSON(&signupReq); err != nil {
		c.JSON(400, gin.H{
			"error": "Invalid request",
		})
		return
	}
	if signupReq.DisplayName == "" {
		signupReq.DisplayName = signupReq.Username
	}

	// Validate username format
	if !utils.IsValidUsername(signupReq.Username) {
		c.JSON(400, gin.H{
			"error": "Username can only contain lowercase letters (a-z), numbers (0-9), dots (.), and hyphens (-)",
		})
		return
	}

	password, err := auth.EncodePassword(signupReq.Password)
	signupReq.Username = html.EscapeString(signupReq.Username)
	signupReq.DisplayName = html.EscapeString(signupReq.DisplayName)

	if err != nil {
		c.JSON(500, gin.H{
			"error": "Error encoding password",
		})
		return
	}
	var insertedUser *uModel.User
	if insertedUser, err = h.userRepo.CreateUser(c, &uModel.User{
		Username:    signupReq.Username,
		Password:    password,
		DisplayName: signupReq.DisplayName,
		Email:       signupReq.Email,
		CreatedAt:   time.Now().UTC(),
		UpdatedAt:   time.Now().UTC(),
	}); err != nil {
		c.JSON(500, gin.H{
			"error": "Error creating user, email already exists or username is taken",
		})
		return
	}
	var userCircle *cModel.Circle
	role := cModel.UserRoleAdmin
	if h.singleCircleInstance {
		// In single-circle mode, every signup joins the shared household circle
		// (ID 1) instead of getting its own. The first signup bootstraps it.
		userCircle, err = h.circleRepo.GetCircleByID(c, 1)
		if err != nil {
			userCircle, err = h.circleRepo.CreateCircle(c, &cModel.Circle{
				Name:       "Home",
				CreatedAt:  time.Now().UTC(),
				UpdatedAt:  time.Now().UTC(),
				InviteCode: utils.GenerateInviteCode(c),
			})
		} else {
			role = cModel.UserRoleMember
		}
	} else {
		userCircle, err = h.circleRepo.CreateCircle(c, &cModel.Circle{
			Name:       signupReq.DisplayName + "'s crew", // CrewTAK
			CreatedAt:  time.Now().UTC(),
			UpdatedAt:  time.Now().UTC(),
			InviteCode: utils.GenerateInviteCode(c),
		})
	}

	if err != nil {
		c.JSON(500, gin.H{
			"error": "Error creating circle",
		})
		return
	}

	if err := h.circleRepo.AddUserToCircle(c, &cModel.UserCircle{
		UserID:    insertedUser.ID,
		CircleID:  userCircle.ID,
		Role:      role,
		IsActive:  true,
		CreatedAt: time.Now().UTC(),
		UpdatedAt: time.Now().UTC(),
	}); err != nil {
		c.JSON(500, gin.H{
			"error": "Error adding user to circle",
		})
		return
	}
	insertedUser.CircleID = userCircle.ID
	if err := h.userRepo.UpdateUser(c, insertedUser); err != nil {
		c.JSON(500, gin.H{
			"error": "Error updating user",
		})
		return
	}
	if err := h.storageRepo.CreateStorageUsage(c, insertedUser.ID, userCircle.ID); err != nil {
		c.JSON(500, gin.H{
			"error": "Error initializing storage",
		})
		return
	}

	c.JSON(201, gin.H{})
}

func (h *Handler) GetUserProfile(c *gin.Context) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{
			"error": "User not authenticated",
		})
		return
	}
	user.Image = h.signer.SignIfLocal(user.Image)
	c.JSON(200, gin.H{
		"res": user,
	})
}

func (h *Handler) syncOIDCRole(c *gin.Context, userID, circleID int, groups []string) {
	logger := logging.FromContext(c)
	resolvedRole, active := auth.ResolveRoleFromGroups(groups, h.oauth2Config.AdminGroups, h.oauth2Config.ManagerGroups)
	if !active {
		return
	}

	currentRole, err := h.circleRepo.GetUserCircleRole(c, circleID, userID)
	if err != nil {
		logger.Warnw("OIDC role sync: failed to get current role", "userID", userID, "circleID", circleID, "err", err)
		return
	}

	if currentRole == cModel.Role(resolvedRole) {
		return
	}

	if err := h.circleRepo.ChangeUserRole(c, circleID, userID, resolvedRole); err != nil {
		logger.Errorw("OIDC role sync: failed to update role", "userID", userID, "circleID", circleID, "resolvedRole", resolvedRole, "err", err)
		return
	}
	logger.Infow("OIDC role sync", "userID", userID, "circleID", circleID, "oldRole", currentRole, "newRole", resolvedRole, "groups", groups)
}

func (h *Handler) thirdPartyAuthCallback(c *gin.Context) {

	// read :provider from path param, if param is google check the token with google if it's valid and fetch the user details:
	logger := logging.FromContext(c)
	provider := c.Param("provider")
	logger.Infow("account.handler.thirdPartyAuthCallback", "provider", provider)

	switch provider {
	case "google":
		c.Set("auth_provider", "3rdPartyAuth")
		type OAuthRequest struct {
			Token    string `json:"token" binding:"required"`
			Provider string `json:"provider" binding:"required"`
		}
		var body OAuthRequest
		if err := c.ShouldBindJSON(&body); err != nil {
			logger.Errorw("account.handler.thirdPartyAuthCallback failed to bind", "err", err)
			c.JSON(http.StatusBadRequest, gin.H{
				"error": "Invalid request: " + err.Error(),
			})
			return
		}

		// logger.Infow("account.handler.thirdPartyAuthCallback", "token", token)
		service, err := oauth2.NewService(c, option.WithHTTPClient(http.DefaultClient))
		if err != nil {
			logger.Errorw("account.handler.thirdPartyAuthCallback failed to create oauth2 service", "err", err)
			c.JSON(http.StatusInternalServerError, gin.H{
				"error": "Authentication service unavailable",
			})
			return
		}

		tokenInfo, err := service.Tokeninfo().AccessToken(body.Token).Do()
		if err != nil {
			logger.Errorw("account.handler.thirdPartyAuthCallback failed to get token info", "err", err)
			c.JSON(http.StatusBadRequest, gin.H{
				"error": "Invalid token",
			})
			return
		}
		logger.Infow("account.handler.thirdPartyAuthCallback", "tokenInfo", tokenInfo)
		if tokenInfo.Audience != h.DonetickCloudConfig.GoogleClientID && tokenInfo.Audience != h.DonetickCloudConfig.GoogleIOSClientID && tokenInfo.Audience != h.DonetickCloudConfig.GoogleAndroidClientID {
			logger.Errorw("account.handler.thirdPartyAuthCallback token audience mismatch", "audience", tokenInfo.Audience)
			c.JSON(http.StatusBadRequest, gin.H{
				"error": "Invalid token",
			})
			return
		}
		userinfo, err := service.Userinfo.Get().Do(googleapi.QueryParameter("access_token", body.Token))
		logger.Infow("account.handler.thirdPartyAuthCallback", "tokenInfo", userinfo)
		if err != nil {
			logger.Errorw("account.handler.thirdPartyAuthCallback failed to get token info", "err", err)
			c.JSON(http.StatusBadRequest, gin.H{
				"error": "Invalid token",
			})
			return
		}

		acc, err := h.userRepo.FindByEmail(c, userinfo.Email)

		if err != nil {
			// create a random password for the user using crypto/rand:
			password := auth.GenerateRandomPassword(12)
			encodedPassword, err := auth.EncodePassword(password) //nolint:ineffassign
			if err != nil {
				logger.Errorw("account.handler.thirdPartyAuthCallback failed to encode password", "err", err)
				c.JSON(http.StatusInternalServerError, gin.H{
					"error": "Unable to create user account",
				})
				return
			}
			account := &uModel.User{
				Username:    userinfo.Id,
				Email:       userinfo.Email,
				Image:       userinfo.Picture,
				Password:    encodedPassword,
				DisplayName: userinfo.GivenName,
				Provider:    uModel.AuthProviderGoogle,
			}
			createdUser, err := h.userRepo.CreateUser(c, account)
			if err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{
					"error": "Unable to create user",
				})
				return

			}
			// Create Circle for the user:
			userCircle, err := h.circleRepo.CreateCircle(c, &cModel.Circle{
				Name:       userinfo.GivenName + "'s crew", // CrewTAK
				CreatedAt:  time.Now().UTC(),
				UpdatedAt:  time.Now().UTC(),
				InviteCode: utils.GenerateInviteCode(c),
			})

			if err != nil {
				c.JSON(500, gin.H{
					"error": "Error creating circle",
				})
				return
			}

			if err := h.circleRepo.AddUserToCircle(c, &cModel.UserCircle{
				UserID:    createdUser.ID,
				CircleID:  userCircle.ID,
				Role:      "admin",
				IsActive:  true,
				CreatedAt: time.Now().UTC(),
				UpdatedAt: time.Now().UTC(),
			}); err != nil {
				c.JSON(500, gin.H{
					"error": "Error adding user to circle",
				})
				return
			}
			createdUser.CircleID = userCircle.ID
			if err := h.userRepo.UpdateUser(c, createdUser); err != nil {
				c.JSON(500, gin.H{
					"error": "Error updating user",
				})
				return
			}
			if err := h.storageRepo.CreateStorageUsage(c, createdUser.ID, userCircle.ID); err != nil {
				c.JSON(500, gin.H{
					"error": "Error initializing storage",
				})
				return
			}
		}
		// Check if user has MFA enabled
		if acc.MFAEnabled {
			// Create MFA session for third-party auth
			sessionToken, err := h.mfaService.GenerateSessionToken()
			if err != nil {
				logger.Errorw("Failed to generate MFA session token", "error", err)
				c.JSON(http.StatusInternalServerError, gin.H{"error": "Authentication failed"})
				return
			}

			mfaSession := &uModel.MFASession{
				SessionToken: sessionToken,
				UserID:       acc.ID,
				AuthMethod:   "google",
				Verified:     false,
				CreatedAt:    time.Now().UTC(),
				ExpiresAt:    time.Now().UTC().Add(10 * time.Minute),
				UserData:     acc.Username,
			}

			if err := h.userRepo.CreateMFASession(c, mfaSession); err != nil {
				logger.Errorw("Failed to create MFA session", "error", err)
				c.JSON(http.StatusInternalServerError, gin.H{"error": "Authentication failed"})
				return
			}

			c.JSON(http.StatusOK, gin.H{
				"mfaRequired":  true,
				"sessionToken": sessionToken,
			})
			return
		}
		// Generate tokens including refresh token:
		tokenResponse, err := h.tokenService.GenerateTokens(c.Request.Context(), acc)
		if err != nil {
			logger.Errorw("Unable to generate tokens", "error", err)
			c.JSON(http.StatusInternalServerError, gin.H{
				"error": "Unable to Generate a Token",
			})
			return
		}
		c.SetCookie("refresh_token", tokenResponse.RefreshToken, int(h.tokenService.RefreshTokenExpiry().Seconds()), "/", "", true, true)
		c.JSON(http.StatusOK, tokenResponse)
		return
	case "apple":
		c.Set("auth_provider", "3rdPartyAuth")
		// AppleAuthRequest matches the structure of the incoming Apple auth payload
		type AppleAuthRequest struct {
			Provider string `json:"provider" binding:"required"`
			Data     struct {
				Provider string `json:"provider"`
				Result   struct {
					IDToken     string `json:"idToken"`
					AccessToken struct {
						Token string `json:"token"`
					} `json:"accessToken"`
					Profile struct {
						User       string `json:"user"`
						GivenName  string `json:"givenName"`
						FamilyName string `json:"familyName"`
						Email      string `json:"email"`
					} `json:"profile"`
				} `json:"result"`
			} `json:"data"`
		}

		var body AppleAuthRequest
		if err := c.ShouldBindJSON(&body); err != nil {
			logger.Errorw("account.handler.thirdPartyAuthCallback (apple) failed to bind", "err", err)
			c.JSON(http.StatusBadRequest, gin.H{
				"error": "Invalid request: " + err.Error(),
			})
			return
		}

		// Validate the ID token - use the JWT from accessToken.token, not the short idToken
		idToken := body.Data.Result.IDToken
		if idToken == "" || len(idToken) < 100 { // JWT tokens are much longer
			// Fallback to accessToken.token which contains the actual JWT
			idToken = body.Data.Result.AccessToken.Token
		}
		userInfo, err := h.appleService.ValidateIDToken(c.Request.Context(), idToken)
		if err != nil {
			logger.Errorw("account.handler.thirdPartyAuthCallback (apple) failed to validate token", "err", err)
			c.JSON(http.StatusBadRequest, gin.H{
				"error": "Invalid Apple ID token",
			})
			return
		}

		logger.Infow("account.handler.thirdPartyAuthCallback (apple)", "userInfo", userInfo)

		// Check if user exists
		acc, err := h.userRepo.FindByEmail(c, userInfo.Email)

		if err != nil {
			// Create user account
			password := auth.GenerateRandomPassword(12)
			encodedPassword, err := auth.EncodePassword(password)
			if err != nil {
				logger.Errorw("account.handler.thirdPartyAuthCallback (apple) failed to encode password", "err", err)
				c.JSON(http.StatusInternalServerError, gin.H{
					"error": "Unable to create user account",
				})
				return
			}

			// Use provided names from profile or fallback to email
			displayName := body.Data.Result.Profile.GivenName
			if displayName == "" {
				displayName = userInfo.Email
			}

			account := &uModel.User{
				Username:    userInfo.Sub,
				Email:       userInfo.Email,
				Password:    encodedPassword,
				DisplayName: displayName,
				Provider:    uModel.AuthProviderApple,
			}

			createdUser, err := h.userRepo.CreateUser(c, account)
			if err != nil {
				logger.Errorw("account.handler.thirdPartyAuthCallback (apple) failed to create user", "err", err)
				c.JSON(http.StatusInternalServerError, gin.H{
					"error": "Unable to create user",
				})
				return
			}

			// Create Circle for the user
			userCircle, err := h.circleRepo.CreateCircle(c, &cModel.Circle{
				Name:       displayName + "'s crew", // CrewTAK
				CreatedAt:  time.Now().UTC(),
				UpdatedAt:  time.Now().UTC(),
				InviteCode: utils.GenerateInviteCode(c),
			})

			if err != nil {
				logger.Errorw("account.handler.thirdPartyAuthCallback (apple) failed to create circle", "err", err)
				c.JSON(500, gin.H{
					"error": "Error creating circle",
				})
				return
			}

			if err := h.circleRepo.AddUserToCircle(c, &cModel.UserCircle{
				UserID:    createdUser.ID,
				CircleID:  userCircle.ID,
				Role:      "admin",
				IsActive:  true,
				CreatedAt: time.Now().UTC(),
				UpdatedAt: time.Now().UTC(),
			}); err != nil {
				logger.Errorw("account.handler.thirdPartyAuthCallback (apple) failed to add user to circle", "err", err)
				c.JSON(500, gin.H{
					"error": "Error adding user to circle",
				})
				return
			}

			createdUser.CircleID = userCircle.ID
			if err := h.userRepo.UpdateUser(c, createdUser); err != nil {
				logger.Errorw("account.handler.thirdPartyAuthCallback (apple) failed to update user", "err", err)
				c.JSON(500, gin.H{
					"error": "Error updating user",
				})
				return
			}
			if err := h.storageRepo.CreateStorageUsage(c, createdUser.ID, userCircle.ID); err != nil {
				logger.Errorw("account.handler.thirdPartyAuthCallback (apple) failed to create storage usage", "err", err)
				c.JSON(500, gin.H{
					"error": "Error initializing storage",
				})
				return
			}

			acc = &uModel.UserDetails{User: *createdUser}
		}

		// Check if user has MFA enabled
		if acc.MFAEnabled {
			// Create MFA session for Apple auth
			sessionToken, err := h.mfaService.GenerateSessionToken()
			if err != nil {
				logger.Errorw("Failed to generate MFA session token", "error", err)
				c.JSON(http.StatusInternalServerError, gin.H{"error": "Authentication failed"})
				return
			}

			mfaSession := &uModel.MFASession{
				SessionToken: sessionToken,
				UserID:       acc.ID,
				AuthMethod:   "apple",
				Verified:     false,
				CreatedAt:    time.Now().UTC(),
				ExpiresAt:    time.Now().UTC().Add(10 * time.Minute),
				UserData:     acc.Username,
			}

			if err := h.userRepo.CreateMFASession(c, mfaSession); err != nil {
				logger.Errorw("Failed to create MFA session", "error", err)
				c.JSON(http.StatusInternalServerError, gin.H{"error": "Authentication failed"})
				return
			}

			c.JSON(http.StatusOK, gin.H{
				"mfaRequired":  true,
				"sessionToken": sessionToken,
			})
			return
		}

		// Generate tokens including refresh token:
		tokenResponse, err := h.tokenService.GenerateTokens(c.Request.Context(), acc)
		if err != nil {
			logger.Errorw("Unable to generate tokens for Apple user", "error", err)
			c.JSON(http.StatusInternalServerError, gin.H{
				"error": "Unable to Generate a Token",
			})
			return
		}
		c.SetCookie("refresh_token", tokenResponse.RefreshToken, int(h.tokenService.RefreshTokenExpiry().Seconds()), "/", "", true, true)
		c.JSON(http.StatusOK, tokenResponse)
		return
	case "oauth2":
		c.Set("auth_provider", "3rdPartyAuth")
		// Read the ID token from the request bod
		type Request struct {
			Code        string `json:"code"`
			RedirectURI string `json:"redirect_uri"`
			Verifier    string `json:"verifier"`
		}
		var req Request
		if err := c.ShouldBindJSON(&req); err != nil {
			logger.Errorw("account.handler.thirdPartyAuthCallback (oauth2) failed to bind request", "err", err)
			c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request: " + err.Error()})
			return
		}

		// Validate that the code is not empty
		if req.Code == "" {
			logger.Errorw("account.handler.thirdPartyAuthCallback (oauth2) empty authorization code")
			c.JSON(http.StatusBadRequest, gin.H{"error": "Authorization code is required"})
			return
		}

		logger.Infow("account.handler.thirdPartyAuthCallback (oauth2) attempting to exchange code", "codeLength", len(req.Code), "redirectURI", req.RedirectURI)

		// Pass the redirect URI from the request if provided, otherwise use config default
		token, err := h.identityProvider.ExchangeToken(c, req.Code, req.RedirectURI, req.Verifier)

		if err != nil {
			logger.Errorw("account.handler.thirdPartyAuthCallback (oauth2) failed to exchange token", "err", err, "code", req.Code[:min(len(req.Code), 10)]+"...")
			// Return a more specific error message based on the OAuth2 error
			if strings.Contains(err.Error(), "invalid_grant") {
				c.JSON(http.StatusBadRequest, gin.H{
					"error": "Authorization code is invalid, expired, or already used. Please try the authentication process again.",
				})
			} else {
				c.JSON(http.StatusInternalServerError, gin.H{
					"error": "Failed to exchange authorization code for token",
				})
			}
			return
		}

		claims, err := h.identityProvider.GetUserInfo(c, token)
		if err != nil {
			logger.Error("account.handler.thirdPartyAuthCallback (oauth2) failed to get claims", "err", err)
		}

		acc, err := h.userRepo.FindByEmail(c, claims.Email)
		if err != nil {
			// Create user
			password := auth.GenerateRandomPassword(12)
			encodedPassword, err := auth.EncodePassword(password)
			if err != nil {
				logger.Error("account.handler.thirdPartyAuthCallback (oauth2) password encoding failed", "err", err)
				c.JSON(http.StatusInternalServerError, gin.H{"error": "Password encoding failed"})
				return
			}
			// Prefer the OIDC `preferred_username` claim for the username;
			// fall back to email so the unique column stays non-empty when
			// the provider doesn't supply one.
			username := claims.Username
			if username == "" {
				username = claims.Email
			}
			account := &uModel.User{
				Username:    username,
				Email:       claims.Email,
				Password:    encodedPassword,
				Image:       claims.Picture,
				DisplayName: claims.DisplayName,
				Provider:    uModel.AuthProviderOAuth2,
			}
			createdUser, err := h.userRepo.CreateUser(c, account)
			if err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{
					"error": "Unable to create user",
				})
				return

			}
			var circleID int
			if h.singleCircleInstance {
				// In single-circle mode, add user to the shared household circle (ID 1).
				// Create it if it doesn't exist yet (first user bootstraps the circle).
				sharedCircle, err := h.circleRepo.GetCircleByID(c, 1)
				if err != nil {
					sharedCircle, err = h.circleRepo.CreateCircle(c, &cModel.Circle{
						Name:       "Home",
						CreatedAt:  time.Now().UTC(),
						UpdatedAt:  time.Now().UTC(),
						InviteCode: utils.GenerateInviteCode(c),
					})
					if err != nil {
						c.JSON(500, gin.H{"error": "Error creating shared circle"})
						return
					}
				}
				circleID = sharedCircle.ID

				// Resolve role from OIDC groups; default to member if no match or no config.
				role := cModel.UserRole(cModel.RoleMember)
				if resolvedRole, active := auth.ResolveRoleFromGroups(claims.Groups, h.oauth2Config.AdminGroups, h.oauth2Config.ManagerGroups); active {
					role = cModel.UserRole(resolvedRole)
				}

				if err := h.circleRepo.AddUserToCircle(c, &cModel.UserCircle{
					UserID:    createdUser.ID,
					CircleID:  circleID,
					Role:      role,
					IsActive:  true,
					CreatedAt: time.Now().UTC(),
					UpdatedAt: time.Now().UTC(),
				}); err != nil {
					c.JSON(500, gin.H{"error": "Error adding user to circle"})
					return
				}
			} else {
				// Default: create a personal circle for the new user.
				userCircle, err := h.circleRepo.CreateCircle(c, &cModel.Circle{
					Name:       claims.DisplayName + "'s crew", // CrewTAK
					CreatedAt:  time.Now().UTC(),
					UpdatedAt:  time.Now().UTC(),
					InviteCode: utils.GenerateInviteCode(c),
				})
				if err != nil {
					c.JSON(500, gin.H{"error": "Error creating circle"})
					return
				}
				circleID = userCircle.ID

				if err := h.circleRepo.AddUserToCircle(c, &cModel.UserCircle{
					UserID:    createdUser.ID,
					CircleID:  circleID,
					Role:      "admin",
					IsActive:  true,
					CreatedAt: time.Now().UTC(),
					UpdatedAt: time.Now().UTC(),
				}); err != nil {
					c.JSON(500, gin.H{"error": "Error adding user to circle"})
					return
				}

				// Sync role from OIDC groups if configured (may demote from admin).
				h.syncOIDCRole(c, createdUser.ID, circleID, claims.Groups)
			}

			createdUser.CircleID = circleID
			if err := h.userRepo.UpdateUser(c, createdUser); err != nil {
				c.JSON(500, gin.H{
					"error": "Error updating user",
				})
				return
			}
			if err := h.storageRepo.CreateStorageUsage(c, createdUser.ID, circleID); err != nil {
				c.JSON(500, gin.H{
					"error": "Error initializing storage",
				})
				return
			}
			acc = &uModel.UserDetails{User: *createdUser}
		}
		// Check if user has MFA enabled
		if acc.MFAEnabled {
			// Create MFA session for OAuth2 auth
			sessionToken, err := h.mfaService.GenerateSessionToken()
			if err != nil {
				logger.Error("Failed to generate MFA session token", "error", err)
				c.JSON(http.StatusInternalServerError, gin.H{"error": "Authentication failed"})
				return
			}

			mfaSession := &uModel.MFASession{
				SessionToken: sessionToken,
				UserID:       acc.ID,
				AuthMethod:   "oauth2",
				Verified:     false,
				CreatedAt:    time.Now().UTC(),
				ExpiresAt:    time.Now().UTC().Add(10 * time.Minute),
				UserData:     acc.Username,
			}

			if err := h.userRepo.CreateMFASession(c, mfaSession); err != nil {
				logger.Error("Failed to create MFA session", "error", err)
				c.JSON(http.StatusInternalServerError, gin.H{"error": "Authentication failed"})
				return
			}

			c.JSON(http.StatusOK, gin.H{
				"mfaRequired":  true,
				"sessionToken": sessionToken,
			})
			return
		}
		// Set profile image from OAuth provider if not already set
		if acc.Image == "" && claims.Picture != "" {
			err := h.userRepo.UpdateUserImage(c, acc.ID, claims.Picture)
			if err != nil {
				logger.Warn("Failed to update profile image", "userID", acc.ID, "err", err)
			}
		}
		// Sync role from OIDC groups on every login (IdP is source of truth).
		h.syncOIDCRole(c, acc.ID, acc.CircleID, claims.Groups)
		// Generate tokens including refresh token:
		tokenResponse, err := h.tokenService.GenerateTokens(c.Request.Context(), acc)
		if err != nil {
			logger.Errorw("Unable to generate tokens", "error", err)
			c.JSON(http.StatusInternalServerError, gin.H{
				"error": "Unable to Generate a Token",
			})
			return
		}
		c.SetCookie("refresh_token", tokenResponse.RefreshToken, int(h.tokenService.RefreshTokenExpiry().Seconds()), "/", "", true, true)
		c.JSON(http.StatusOK, tokenResponse)
		return
	}
}

func (h *Handler) resetPassword(c *gin.Context) {
	log := logging.FromContext(c)
	type ResetPasswordReq struct {
		Email string `json:"email" binding:"required,email"`
	}
	var req ResetPasswordReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": "Invalid request: " + err.Error(),
		})
		return
	}
	user, err := h.userRepo.FindByEmail(c, req.Email)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{})
		log.Error("account.handler.resetPassword failed to find user")
		return
	}
	if user.Provider != 0 {
		// user create account thought login with Gmail. they can reset the password they just need to login with google again
		c.JSON(
			http.StatusForbidden,
			gin.H{
				"error": "User account created with google login. Please login with google",
			},
		)
		return
	}
	// generate a random password:
	token, err := auth.GenerateEmailResetToken(c)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"error": "Unable to generate token",
		})
		return
	}

	// CrewTAK: lookups ignore case, so use the address as stored.
	req.Email = user.Email
	err = h.userRepo.SetPasswordResetToken(c, req.Email, token)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"error": "Unable to generate password",
		})
		return
	}
	// send an email to the user with the new password:
	err = h.email.SendResetPasswordEmail(c, req.Email, token)
	if err != nil {
		log.Errorw("account.handler.resetPassword failed to send email", "err", err)
		c.JSON(http.StatusInternalServerError, gin.H{
			"error": "Unable to send email",
		})
		return
	}

	// send an email to the user with the new password:
	c.JSON(http.StatusOK, gin.H{})
}

func (h *Handler) updateUserPassword(c *gin.Context) {
	logger := logging.FromContext(c)
	// read the code from query param:
	code := c.Query("c")
	email, code, err := email.DecodeEmailAndCode(code)
	if err != nil {
		logger.Errorw("account.handler.verify failed to decode email and code", "err", err)
		c.JSON(http.StatusBadRequest, gin.H{
			"error": "Invalid code",
		})
		return

	}
	// read password from body:
	type RequestBody struct {
		Password string `json:"password" binding:"required,min=8,max=64"`
	}
	var body RequestBody
	if err := c.ShouldBindJSON(&body); err != nil {
		logger.Errorw("user.handler.resetAccountPassword failed to bind", "err", err)
		c.JSON(http.StatusBadRequest, gin.H{
			"error": "Invalid request: " + err.Error(),
		})
		return

	}
	password, err := auth.EncodePassword(body.Password)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"error": "Unable to process password",
		})
		return
	}

	err = h.userRepo.UpdatePasswordByToken(c.Request.Context(), email, code, password)
	if err != nil {
		logger.Errorw("account.handler.resetAccountPassword failed to reset password", "err", err)
		c.JSON(http.StatusInternalServerError, gin.H{
			"error": "Unable to reset password",
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{})

}

func (h *Handler) UpdateUserDetails(c *gin.Context) {
	type UpdateUserReq struct {
		DisplayName *string `json:"displayName" binding:"omitempty"`
		ChatID      *int64  `json:"chatID" binding:"omitempty"`
		Image       *string `json:"image" binding:"omitempty"`
		Timezone    *string `json:"timezone" binding:"omitempty"`
	}
	user, ok := auth.CurrentUser(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{
			"error": "User not authenticated",
		})
		return
	}
	var req UpdateUserReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(400, gin.H{
			"error": "Invalid request: " + err.Error(),
		})
		return
	}
	// update non-nil fields:
	if req.DisplayName != nil {
		user.DisplayName = html.EscapeString(*req.DisplayName)
	}
	if req.ChatID != nil {
		user.ChatID = *req.ChatID
	}
	if req.Image != nil {
		user.Image = *req.Image
	}
	if req.Timezone != nil {
		if !utils.IsValidTimezone(*req.Timezone) {
			c.JSON(400, gin.H{
				"error": "Invalid timezone",
			})
			return
		}
		user.Timezone = *req.Timezone
	}

	if err := h.userRepo.UpdateUser(c, &user.User); err != nil {
		c.JSON(500, gin.H{
			"error": "Error updating user",
		})
		return
	}
	c.JSON(200, user)
}

func (h *Handler) CreateLongLivedToken(c *gin.Context) {
	currentUser, ok := auth.CurrentUser(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "User not authenticated"})
		return
	}

	type TokenRequest struct {
		Name    string `json:"name" binding:"required"`
		MFACode string `json:"mfaCode"` // Optional MFA code for enhanced security
	}
	var req TokenRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request: " + err.Error()})
		return
	}

	// If user has MFA enabled and provides an MFA code, verify it
	if currentUser.MFAEnabled && req.MFACode != "" {
		valid, newUsedCodes, err := h.mfaService.IsCodeValid(
			currentUser.MFASecret,
			currentUser.MFABackupCodes,
			currentUser.MFARecoveryUsed,
			req.MFACode,
		)

		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to validate MFA code"})
			return
		}

		if !valid {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid MFA code"})
			return
		}

		// Update used codes if a backup code was used
		if newUsedCodes != currentUser.MFARecoveryUsed {
			if err := h.userRepo.UpdateMFARecoveryCodes(c, currentUser.ID, newUsedCodes); err != nil {
				logging.FromContext(c).Errorw("Failed to update recovery codes", "error", err)
			}
		}
	}

	// Step 1: Generate a secure random number
	randomBytes := make([]byte, 16) // 128 bits are enough for strong randomness
	_, err := rand.Read(randomBytes)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to generate random part of the token"})
		return
	}

	tokenBody := hex.EncodeToString(randomBytes)

	tokenModel, err := h.userRepo.StoreAPIToken(c, currentUser.ID, req.Name, tokenBody, uModel.APITokenPrefix)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to store the token"})
		return
	}

	type createTokenResponse struct {
		ID        int       `json:"id"`
		Name      string    `json:"name"`
		UserID    int       `json:"userId"`
		Token     string    `json:"token"`
		Prefix    *string   `json:"prefix"`
		CreatedAt time.Time `json:"createdAt"`
	}
	resModel := createTokenResponse{
		ID:        tokenModel.ID,
		Name:      tokenModel.Name,
		UserID:    tokenModel.UserID,
		Token:     uModel.BuildFullToken(uModel.APITokenPrefix, tokenBody),
		Prefix:    tokenModel.Prefix,
		CreatedAt: tokenModel.CreatedAt,
	}

	response := gin.H{"res": resModel}

	// If user has MFA enabled but didn't provide a code, suggest using MFA for enhanced security
	if currentUser.MFAEnabled && req.MFACode == "" {
		response["message"] = "API token created successfully. For enhanced security, consider providing an MFA code when creating API tokens."
	}

	c.JSON(http.StatusOK, response)
}

const tokenMask = "********" // Used for masking the token to display it after creation (8 asterisks)

func (h *Handler) GetAllUserToken(c *gin.Context) {
	currentUser, ok := auth.CurrentUser(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "User not authenticated"})
		return
	}

	tokens, err := h.userRepo.GetAllUserTokens(c, currentUser.ID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to get user tokens"})
		return
	}

	type listTokenResponse struct {
		ID          int       `json:"id"`
		Name        string    `json:"name"`
		UserID      int       `json:"userId"`
		MaskedToken *string   `json:"maskedToken"`
		CreatedAt   time.Time `json:"createdAt"`
	}
	resModels := make([]listTokenResponse, len(tokens))
	for i := range tokens {
		resModels[i] = listTokenResponse{
			ID:        tokens[i].ID,
			Name:      tokens[i].Name,
			UserID:    tokens[i].UserID,
			CreatedAt: tokens[i].CreatedAt,
		}
		if tokens[i].Prefix != nil && tokens[i].Suffix != nil {
			maskedToken := fmt.Sprintf("%s%s%s", *tokens[i].Prefix, tokenMask, *tokens[i].Suffix)
			resModels[i].MaskedToken = &maskedToken
		}
	}

	c.JSON(http.StatusOK, gin.H{"res": resModels})

}

func (h *Handler) DeleteUserToken(c *gin.Context) {
	currentUser, ok := auth.CurrentUser(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "User not authenticated"})
		return
	}

	tokenID := c.Param("id")

	err := h.userRepo.DeleteAPIToken(c, currentUser.ID, tokenID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to delete the token"})
		return
	}

	c.JSON(http.StatusOK, gin.H{})
}

func (h *Handler) UpdateNotificationTarget(c *gin.Context) {
	currentUser, ok := auth.CurrentUser(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "User not authenticated"})
		return
	}

	type Request struct {
		Type   nModel.NotificationPlatform `json:"type"`
		Target string                      `json:"target"`
	}

	var req Request
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request: " + err.Error()})
		return
	}
	if req.Type == nModel.NotificationPlatformNone {
		err := h.userRepo.DeleteNotificationTarget(c, currentUser.ID)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to delete notification target"})
			return
		}
		c.JSON(http.StatusOK, gin.H{})
		return
	}

	err := h.userRepo.UpdateNotificationTarget(c, currentUser.ID, req.Target, req.Type)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update notification target"})
		return
	}

	err = h.userRepo.UpdateNotificationTargetForAllNotifications(c, currentUser.ID, req.Target, req.Type)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update notification target for all notifications"})
		return
	}

	c.JSON(http.StatusOK, gin.H{})
}

func (h *Handler) updateUserPasswordLoggedInOnly(c *gin.Context) {
	if h.isDonetickDotCom {
		// only enable this feature for self-hosted instances
		c.JSON(http.StatusForbidden, gin.H{"error": "This action is not allowed on donetick.com"})
		return
	}
	logger := logging.FromContext(c)
	type RequestBody struct {
		Password string `json:"password" binding:"required,min=8,max=64"`
	}
	var body RequestBody
	if err := c.ShouldBindJSON(&body); err != nil {
		logger.Errorw("user.handler.resetAccountPassword failed to bind", "err", err)
		c.JSON(http.StatusBadRequest, gin.H{
			"error": "Invalid request: " + err.Error(),
		})
		return
	}

	currentUser, ok := auth.CurrentUser(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "User not authenticated"})
		return
	}

	password, err := auth.EncodePassword(body.Password)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"error": "Unable to process password",
		})
		return
	}

	err = h.userRepo.UpdatePasswordByUserId(c.Request.Context(), currentUser.ID, password)
	if err != nil {
		logger.Errorw("account.handler.resetAccountPassword failed to reset password", "err", err)
		c.JSON(http.StatusInternalServerError, gin.H{
			"error": "Unable to reset password",
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{})
}

func (h *Handler) setWebhook(c *gin.Context) {
	currentUser, ok := auth.CurrentUser(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "User not authenticated"})
		return
	}

	type Request struct {
		URL *string `json:"url"`
	}

	var req Request
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request: " + err.Error()})
		return
	}

	if !currentUser.IsPlusMember() {
		c.JSON(http.StatusForbidden, gin.H{"error": "This action is only available for Plus members"})
		return
	}

	// get circle admins
	admins, err := h.circleRepo.GetCircleAdmins(c, currentUser.CircleID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to get circle details"})
		return
	}

	// confirm that the user is an admin:
	isAdmin := false
	for _, admin := range admins {
		if admin.ID == currentUser.ID {
			isAdmin = true
			break
		}
	}
	if !isAdmin {
		c.JSON(http.StatusForbidden, gin.H{"error": "You are not an admin"})
		return
	}

	err = h.circleRepo.SetWebhookURL(c, currentUser.CircleID, req.URL)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to set webhook URL"})
		return
	}
	c.JSON(http.StatusOK, gin.H{})
}

func (h *Handler) updateProfilePhoto(c *gin.Context) {
	currentUser, ok := auth.CurrentUser(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "User not authenticated"})
		return
	}

	file, err := c.FormFile("file")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid file"})
		return
	}
	// CrewTAK: case-insensitive (phones often send ".JPG") and safe when the
	// name has no extension.
	fileExtension := strings.ToLower(filepath.Ext(file.Filename))
	// validate file extension:
	if fileExtension != ".jpg" && fileExtension != ".jpeg" && fileExtension != ".png" && fileExtension != ".webp" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid file extension"})
		return
	}

	// Use a random UUID for the filename so the path is not guessable from
	// the username — this matters when the bucket is configured for public
	// reads (storage.public_read: true) and the URL is served unsigned.
	// UPDATE: we add back userID but kept the UUID to avoid collisions and make it unguessable.
	// the currentUser.ID help managing the storage usage for each user

	filename := fmt.Sprintf("profiles/%d/%s%s", currentUser.ID, uuid.New().String(), fileExtension)

	openedFile, err := file.Open()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to open file"})
		return
	}
	defer openedFile.Close()

	err = h.storage.SavePublic(c, filename, openedFile)
	if err != nil {
		logging.FromContext(c).Errorw("Failed to save profile photo", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to save file"})
		return
	}

	// Resolve the URL before persisting. For S3 with a public bucket host this
	// is a permanent bare URL; for local or unconfigured public bucket it is a
	// raw path that SignIfLocal will sign on each read.
	photoURL, err := h.storage.GetPublicURL(c, filename)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to resolve profile photo URL"})
		return
	}

	// Clean up the previous profile photo when it is a locally-stored path.
	// Full https:// URLs (OIDC picture claims or public-bucket URLs) are
	// skipped — public-bucket objects accumulate until a future cleanup pass.
	if prev := currentUser.Image; prev != "" &&
		!strings.HasPrefix(prev, "http://") &&
		!strings.HasPrefix(prev, "https://") {
		// Legacy rows stored the storage base directory in the path
		// (e.g. "uploads/profiles/..."); storage.Delete expects a key
		// relative to BasePath.
		if idx := strings.Index(prev, "profiles/"); idx > 0 {
			prev = prev[idx:]
		}
		if derr := h.storage.Delete(c, []string{prev}); derr != nil {
			logging.FromContext(c).Warnw("Failed to delete previous profile photo", "path", prev, "error", derr)
		}
	}

	err = h.userRepo.UpdateUserImage(c, currentUser.ID, photoURL)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update profile photo"})
		return
	}
	// SignIfLocal passes through https:// URLs unchanged, so the response is
	// correct regardless of whether a public bucket host is configured.
	c.JSON(http.StatusOK, gin.H{"sign": h.signer.SignIfLocal(photoURL)})
}

func (h *Handler) getStorageUsage(c *gin.Context) {
	currentUser, ok := auth.CurrentUser(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "User not authenticated"})
		return
	}

	used, available, err := h.storageRepo.GetStorageStats(c, currentUser)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to get storage usage"})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"res": gin.H{
			"used":  used,
			"total": available,
		},
	})

}

// Account deletion request/response types
type AccountDeletionRequest struct {
	Password        string                 `json:"password" binding:"required"`
	TransferOptions []CircleTransferOption `json:"transferOptions,omitempty"`
	Confirmation    string                 `json:"confirmation" binding:"required"` // Must be "DELETE"
}

type AccountDeletionCheckRequest struct {
	Password string `json:"password" binding:"required"`
}

func (h *Handler) checkAccountDeletion(c *gin.Context) {
	currentUser, ok := auth.CurrentUser(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "User not authenticated"})
		return
	}

	var req AccountDeletionCheckRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	// Verify password
	if auth.Matches(currentUser.Password, req.Password) != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid password"})
		return
	}

	// Check what would be deleted (dry run)
	result, err := h.deletionService.CheckUserAccountDeletion(c.Request.Context(), currentUser.ID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to check account deletion: " + err.Error()})
		return
	}

	c.JSON(http.StatusOK, result)
}

func (h *Handler) deleteAccount(c *gin.Context) {
	currentUser, ok := auth.CurrentUser(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "User not authenticated"})
		return
	}

	var req AccountDeletionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	// Validate confirmation text
	if req.Confirmation != "DELETE" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Confirmation text must be 'DELETE'"})
		return
	}

	// Verify password
	if auth.Matches(currentUser.Password, req.Password) != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Invalid password"})
		return
	}

	// Perform account deletion
	result, err := h.deletionService.DeleteUserAccount(c.Request.Context(), currentUser.ID, req.TransferOptions)
	if err != nil {
		logging.DefaultLogger().Errorf("Failed to delete account for user %d: %v", currentUser.ID, err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to delete account: " + err.Error()})
		return
	}

	if !result.Success {
		c.JSON(http.StatusBadRequest, result)
		return
	}

	// Log the account deletion
	logging.DefaultLogger().Infof("Account deleted successfully for user %d (%s)", currentUser.ID, currentUser.Username)

	c.JSON(http.StatusOK, result)
}

// Child User Management endpoints

// CreateChildUserRequest represents the request to create a child user
type CreateChildUserRequest struct {
	ChildName   string `json:"childName" binding:"required,min=2,max=20"`
	DisplayName string `json:"displayName"`
	Password    string `json:"password" binding:"required,min=8,max=64"`
	CrewShift   string `json:"crewShift"`
	// Role in the crew: member (default), manager or admin.
	Role string `json:"role"`
	// Optional email, for future notifications and password resets.
	Email string `json:"email"`
	// Optional rank, qualifications and hire date (YYYY-MM-DD).
	CrewRank       string   `json:"crewRank"`
	Qualifications []string `json:"qualifications"`
	HireDate       string   `json:"hireDate"`
	// Union member (IAFF); off unless ticked.
	UnionMember bool `json:"unionMember"`
}

// UpdateUnionMemberRequest ticks or unticks someone as a union member.
type UpdateUnionMemberRequest struct {
	UserID      int  `json:"userId" binding:"required"`
	UnionMember bool `json:"unionMember"`
}

// UpdateCrewRankRequest sets (or, when empty, clears) someone's rank.
type UpdateCrewRankRequest struct {
	UserID   int    `json:"userId" binding:"required"`
	CrewRank string `json:"crewRank"`
}

// UpdateCrewQualsRequest replaces someone's qualifications (empty clears).
type UpdateCrewQualsRequest struct {
	UserID         int      `json:"userId" binding:"required"`
	Qualifications []string `json:"qualifications"`
}

// UpdateHireDateRequest sets (or, when empty, clears) someone's hire date.
type UpdateHireDateRequest struct {
	UserID   int    `json:"userId" binding:"required"`
	HireDate string `json:"hireDate"`
}

const (
	errCrewRank     = "Unknown rank"
	errCrewQuals    = "Unknown qualification"
	errCrewHireDate = "Hire date must be a real date (YYYY-MM-DD)"
)

// UpdateCrewRoleRequest sets someone's crew role (member, manager, admin).
type UpdateCrewRoleRequest struct {
	UserID int    `json:"userId" binding:"required"`
	Role   string `json:"role" binding:"required"`
}

// normalizeCrewRole maps the role sent by the Crew Users page to a crew
// role. Empty means member.
func normalizeCrewRole(role string) (cModel.Role, bool) {
	r := cModel.Role(strings.ToLower(strings.TrimSpace(role)))
	if r == "" {
		return cModel.RoleMember, true
	}
	return r, cModel.IsValidRole(r)
}

// UpdateCrewShiftRequest sets which crew group a user is in.
type UpdateCrewShiftRequest struct {
	UserID    int    `json:"userId" binding:"required"`
	CrewShift string `json:"crewShift"`
}

// UpdateCrewEmailRequest sets (or, when empty, clears) a crew login's email.
type UpdateCrewEmailRequest struct {
	UserID int    `json:"userId" binding:"required"`
	Email  string `json:"email"`
}

// normalizeCrewEmail trims and lowercases an email typed on the Crew Users
// page. Empty is allowed (email is optional); anything else must look like a
// single plain address.
func normalizeCrewEmail(email string) (string, bool) {
	e := strings.ToLower(strings.TrimSpace(email))
	if e == "" {
		return "", true
	}
	if len(e) > 254 {
		return "", false
	}
	addr, err := mail.ParseAddress(e)
	if err != nil || addr.Address != e || addr.Name != "" {
		return "", false
	}
	return e, true
}

// emailTakenByOther reports whether another account already uses email.
func (h *Handler) emailTakenByOther(c *gin.Context, email string, userID int) bool {
	if email == "" {
		return false
	}
	existing, err := h.userRepo.FindByEmail(c, email)
	return err == nil && existing != nil && existing.ID != userID
}

// UpdateChildPasswordRequest represents the request to update a child user's password
type UpdateChildPasswordRequest struct {
	ChildUserID int    `json:"childUserId" binding:"required"`
	Password    string `json:"password" binding:"required,min=8,max=64"`
}

// ChildUserResponse represents the response for child user operations
type ChildUserResponse struct {
	ID          int    `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
	UserType    string `json:"userType"`
	CrewShift   string `json:"crewShift"`
	Role        string `json:"role"`
	Email       string `json:"email"`
	CreatedAt   string `json:"createdAt"`
	// CrewTAK: rank, qualifications and hire date (YYYY-MM-DD).
	CrewRank       string   `json:"crewRank"`
	Qualifications []string `json:"qualifications"`
	HireDate       string   `json:"hireDate"`
	UnionMember    bool     `json:"unionMember"`
}

// crewManager returns the signed-in (non-impersonated) user if they may
// manage crew accounts: the original account owner, or anyone holding the
// admin role in their crew. Writes the error response and returns false
// otherwise.
func (h *Handler) crewManager(c *gin.Context) (*uModel.UserDetails, bool) {
	actualUser, _, _ := auth.CurrentUserWithImpersonation(c)
	if actualUser == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "User not authenticated"})
		return nil, false
	}
	if actualUser.UserType == uModel.UserTypeParent {
		return actualUser, true
	}
	role, err := h.circleRepo.GetUserCircleRole(c, actualUser.CircleID, actualUser.ID)
	if err != nil || role != cModel.RoleAdmin {
		c.JSON(http.StatusForbidden, gin.H{"error": "Only crew admins can manage user accounts"})
		return nil, false
	}
	return actualUser, true
}

// crewAccountOwnerID is the account every crew login hangs off: the manager
// themself if they are the original owner, otherwise their own parent.
func crewAccountOwnerID(manager *uModel.UserDetails) *int {
	if manager.UserType == uModel.UserTypeParent {
		id := manager.ID
		return &id
	}
	return manager.ParentUserID
}

// managedCrewUser loads a crew login the manager may change: a non-owner
// account in the manager's crew. Writes the error response on failure.
func (h *Handler) managedCrewUser(c *gin.Context, manager *uModel.UserDetails, userID int) (*uModel.User, bool) {
	target, err := h.userRepo.GetUserByID(c, userID)
	if err != nil || target == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "User not found"})
		return nil, false
	}
	if target.UserType != uModel.UserTypeChild || target.CircleID != manager.CircleID {
		c.JSON(http.StatusForbidden, gin.H{"error": "You can only manage users in your own crew"})
		return nil, false
	}
	return target, true
}

func (h *Handler) createChildUser(c *gin.Context) {
	manager, ok := h.crewManager(c)
	if !ok {
		return
	}

	var req CreateChildUserRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	// CrewTAK: the name typed here is the whole username, no owner prefix.
	username := strings.ToLower(strings.TrimSpace(req.ChildName))
	if !utils.IsValidUsername(username) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Usernames can only use lowercase letters, numbers, dots and hyphens"})
		return
	}
	if existing, err := h.userRepo.GetUserByUsername(c, username); err == nil && existing != nil {
		c.JSON(http.StatusConflict, gin.H{"error": "That username is already taken"})
		return
	}

	if req.DisplayName == "" {
		req.DisplayName = req.ChildName
	}
	crewShift, okShift := uModel.NormalizeCrewShift(req.CrewShift)
	if !okShift {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Shift must be A, B, C, Ops or Chief"})
		return
	}
	role, okRole := normalizeCrewRole(req.Role)
	if !okRole {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Role must be crew, manager or admin"})
		return
	}
	email, okEmail := normalizeCrewEmail(req.Email)
	if !okEmail {
		c.JSON(http.StatusBadRequest, gin.H{"error": "That doesn't look like a valid email address"})
		return
	}
	if h.emailTakenByOther(c, email, 0) {
		c.JSON(http.StatusConflict, gin.H{"error": "That email is already used by another account"})
		return
	}
	crewRank, okRank := uModel.NormalizeCrewRank(req.CrewRank)
	if !okRank {
		c.JSON(http.StatusBadRequest, gin.H{"error": errCrewRank})
		return
	}
	crewQuals, okQuals := uModel.NormalizeCrewQuals(req.Qualifications)
	if !okQuals {
		c.JSON(http.StatusBadRequest, gin.H{"error": errCrewQuals})
		return
	}
	hireDate, okHire := uModel.NormalizeHireDate(req.HireDate)
	if !okHire {
		c.JSON(http.StatusBadRequest, gin.H{"error": errCrewHireDate})
		return
	}

	encodedPassword, err := auth.EncodePassword(req.Password)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to process password"})
		return
	}

	childUser := &uModel.User{
		Username:     username,
		DisplayName:  html.EscapeString(req.DisplayName),
		Password:     encodedPassword,
		CircleID:     manager.CircleID,
		ParentUserID: crewAccountOwnerID(manager),
		UserType:     uModel.UserTypeChild,
		Provider:     uModel.AuthProviderDonetick,
		CrewShift:    crewShift,
		CrewRank:     crewRank,
		CrewQuals:    crewQuals,
		HireDate:     hireDate,
		UnionMember:  req.UnionMember,
		Email:        email,
		CreatedAt:    time.Now().UTC(),
		UpdatedAt:    time.Now().UTC(),
	}

	if err := childUser.ValidateChildUser(); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	createdUser, err := h.userRepo.CreateUser(c, childUser)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create user"})
		return
	}

	if err := h.circleRepo.AddUserToCircle(c, &cModel.UserCircle{
		UserID:    createdUser.ID,
		CircleID:  manager.CircleID,
		Role:      cModel.UserRole(role),
		IsActive:  true,
		CreatedAt: time.Now().UTC(),
		UpdatedAt: time.Now().UTC(),
	}); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to add user to crew"})
		return
	}

	c.JSON(http.StatusCreated, gin.H{"res": ChildUserResponse{
		ID:          createdUser.ID,
		Username:    createdUser.Username,
		DisplayName: createdUser.DisplayName,
		UserType:    "child",
		CrewShift:   createdUser.CrewShift,
		Role:        string(role),
		Email:       createdUser.Email,
		CreatedAt:   createdUser.CreatedAt.Format(time.RFC3339),

		CrewRank:       createdUser.CrewRank,
		Qualifications: uModel.SplitCrewQuals(createdUser.CrewQuals),
		HireDate:       createdUser.HireDate,
		UnionMember:    createdUser.UnionMember,
	}})
}

func (h *Handler) updateChildPassword(c *gin.Context) {
	manager, ok := h.crewManager(c)
	if !ok {
		return
	}

	var req UpdateChildPasswordRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	if _, ok := h.managedCrewUser(c, manager, req.ChildUserID); !ok {
		return
	}

	encodedPassword, err := auth.EncodePassword(req.Password)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to process password"})
		return
	}

	if err := h.userRepo.UpdatePasswordByUserId(c.Request.Context(), req.ChildUserID, encodedPassword); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update password"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "Password updated"})
}

// updateCrewShift sets which crew group (A, B, C, Ops, Chief) a crew login
// is in. Crew admins only, same as the other Crew Users actions.
func (h *Handler) updateCrewShift(c *gin.Context) {
	manager, ok := h.crewManager(c)
	if !ok {
		return
	}

	var req UpdateCrewShiftRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	shift, valid := uModel.NormalizeCrewShift(req.CrewShift)
	if !valid {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Shift must be A, B, C, Ops or Chief"})
		return
	}

	if _, ok := h.managedCrewUser(c, manager, req.UserID); !ok {
		return
	}

	if err := h.userRepo.UpdateCrewShift(c.Request.Context(), req.UserID, shift); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update shift"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"res": gin.H{"userId": req.UserID, "crewShift": shift}})
}

// updateCrewRank sets or clears a crew login's rank. Crew admins only, same
// as the other Crew Users actions.
func (h *Handler) updateCrewRank(c *gin.Context) {
	manager, ok := h.crewManager(c)
	if !ok {
		return
	}
	var req UpdateCrewRankRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	rank, valid := uModel.NormalizeCrewRank(req.CrewRank)
	if !valid {
		c.JSON(http.StatusBadRequest, gin.H{"error": errCrewRank})
		return
	}
	if _, ok := h.managedCrewUser(c, manager, req.UserID); !ok {
		return
	}
	if err := h.userRepo.UpdateCrewRank(c.Request.Context(), req.UserID, rank); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update rank"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"res": gin.H{"userId": req.UserID, "crewRank": rank}})
}

// updateCrewQuals replaces a crew login's qualifications. Crew admins only.
func (h *Handler) updateCrewQuals(c *gin.Context) {
	manager, ok := h.crewManager(c)
	if !ok {
		return
	}
	var req UpdateCrewQualsRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	quals, valid := uModel.NormalizeCrewQuals(req.Qualifications)
	if !valid {
		c.JSON(http.StatusBadRequest, gin.H{"error": errCrewQuals})
		return
	}
	if _, ok := h.managedCrewUser(c, manager, req.UserID); !ok {
		return
	}
	if err := h.userRepo.UpdateCrewQuals(c.Request.Context(), req.UserID, quals); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update qualifications"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"res": gin.H{"userId": req.UserID, "qualifications": uModel.SplitCrewQuals(quals)}})
}

// updateUnionMember ticks or unticks a crew login as a union member (who
// can see the IAFF Union module). Crew admins only.
func (h *Handler) updateUnionMember(c *gin.Context) {
	manager, ok := h.crewManager(c)
	if !ok {
		return
	}
	var req UpdateUnionMemberRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if _, ok := h.managedCrewUser(c, manager, req.UserID); !ok {
		return
	}
	if err := h.userRepo.UpdateUnionMember(c.Request.Context(), req.UserID, req.UnionMember); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update union member"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"res": gin.H{"userId": req.UserID, "unionMember": req.UnionMember}})
}

// updateHireDate sets or clears a crew login's hire date. Crew admins only.
func (h *Handler) updateHireDate(c *gin.Context) {
	manager, ok := h.crewManager(c)
	if !ok {
		return
	}
	var req UpdateHireDateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	hireDate, valid := uModel.NormalizeHireDate(req.HireDate)
	if !valid {
		c.JSON(http.StatusBadRequest, gin.H{"error": errCrewHireDate})
		return
	}
	if _, ok := h.managedCrewUser(c, manager, req.UserID); !ok {
		return
	}
	if err := h.userRepo.UpdateHireDate(c.Request.Context(), req.UserID, hireDate); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update hire date"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"res": gin.H{"userId": req.UserID, "hireDate": hireDate}})
}

// updateCrewEmail sets or clears a crew login's email (optional; used later
// for notifications and password resets). Crew admins only, same as the
// other Crew Users actions. Emails are unique across accounts.
func (h *Handler) updateCrewEmail(c *gin.Context) {
	manager, ok := h.crewManager(c)
	if !ok {
		return
	}

	var req UpdateCrewEmailRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	email, valid := normalizeCrewEmail(req.Email)
	if !valid {
		c.JSON(http.StatusBadRequest, gin.H{"error": "That doesn't look like a valid email address"})
		return
	}

	if _, ok := h.managedCrewUser(c, manager, req.UserID); !ok {
		return
	}
	if h.emailTakenByOther(c, email, req.UserID) {
		c.JSON(http.StatusConflict, gin.H{"error": "That email is already used by another account"})
		return
	}

	if err := h.userRepo.UpdateEmail(c.Request.Context(), req.UserID, email); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update email"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"res": gin.H{"userId": req.UserID, "email": email}})
}

// updateCrewRole sets a crew login's role: member (shown as "Crew"),
// manager or admin. Crew admins only, same as the other Crew Users actions.
// The original account owner isn't a crew login, so it can't be changed.
func (h *Handler) updateCrewRole(c *gin.Context) {
	manager, ok := h.crewManager(c)
	if !ok {
		return
	}

	var req UpdateCrewRoleRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	role, valid := normalizeCrewRole(req.Role)
	if !valid {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Role must be crew, manager or admin"})
		return
	}
	if req.UserID == manager.ID {
		c.JSON(http.StatusBadRequest, gin.H{"error": "You can't change your own role"})
		return
	}

	if _, ok := h.managedCrewUser(c, manager, req.UserID); !ok {
		return
	}

	if err := h.circleRepo.ChangeUserRole(c.Request.Context(), manager.CircleID, req.UserID, role); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update role"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"res": gin.H{"userId": req.UserID, "role": string(role)}})
}

func (h *Handler) deleteChildUser(c *gin.Context) {
	manager, ok := h.crewManager(c)
	if !ok {
		return
	}

	childID := 0
	if _, err := fmt.Sscanf(c.Param("id"), "%d", &childID); err != nil || childID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid user ID"})
		return
	}
	if childID == manager.ID {
		c.JSON(http.StatusBadRequest, gin.H{"error": "You can't delete your own account here"})
		return
	}

	if _, ok := h.managedCrewUser(c, manager, childID); !ok {
		return
	}

	result, err := h.deletionService.DeleteUserAccount(c.Request.Context(), childID, nil)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to delete user: " + err.Error()})
		return
	}
	if !result.Success {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to delete user"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "User deleted"})
}

func (h *Handler) getChildUsers(c *gin.Context) {
	manager, ok := h.crewManager(c)
	if !ok {
		return
	}

	childUsers, err := h.userRepo.GetChildUsersByCircleID(c, manager.CircleID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to get users"})
		return
	}

	// Each user's crew role, shown and changed on the Crew Users page.
	roles := map[int]string{}
	if members, err := h.circleRepo.GetCircleUsers(c, manager.CircleID); err == nil {
		for _, m := range members {
			roles[m.UserID] = string(m.Role)
		}
	}

	response := []ChildUserResponse{}
	for _, child := range childUsers {
		role := roles[child.ID]
		if role == "" {
			role = string(cModel.RoleMember)
		}
		response = append(response, ChildUserResponse{
			ID:          child.ID,
			Username:    child.Username,
			DisplayName: child.DisplayName,
			UserType:    "child",
			CrewShift:   child.CrewShift,
			Role:        role,
			Email:       child.Email,
			CreatedAt:   child.CreatedAt.Format(time.RFC3339),

			CrewRank:       child.CrewRank,
			Qualifications: uModel.SplitCrewQuals(child.CrewQuals),
			HireDate:       child.HireDate,
			UnionMember:    child.UnionMember,
		})
	}

	c.JSON(http.StatusOK, gin.H{"res": response})
}

// RefreshRequest represents a refresh token request
type RefreshRequest struct {
	RefreshToken string `json:"refreshToken"`
}

// logout handles user logout by clearing cookies and revoking refresh tokens
func (h *Handler) logout(c *gin.Context) {
	logger := logging.FromContext(c)

	// Try to get refresh token from cookie first (httpOnly), fallback to body
	refreshToken, err := c.Cookie("refresh_token")
	if err != nil {
		// Fallback to JSON body for backward compatibility
		var req RefreshRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			// No token provided, but logout should still succeed
			refreshToken = ""
		} else {
			refreshToken = req.RefreshToken
		}
	}

	// Revoke the refresh token if we have one
	if refreshToken != "" {
		// Hash the refresh token before looking it up (tokens are stored hashed)
		tokenHash := hashToken(refreshToken)

		// Get the session by token hash
		session, err := h.userRepo.GetUserSessionByTokenHash(c.Request.Context(), tokenHash)
		if err != nil {
			logger.Infow("Refresh token session not found during logout", "note", "Token may already be expired or invalid")
			// Don't return error - logout should always succeed from client perspective
		} else {
			// Revoke the session
			if err := h.userRepo.RevokeSession(c.Request.Context(), session.ID); err != nil {
				logger.Errorw("Failed to revoke session during logout", "error", err)
				// Don't return error - logout should always succeed from client perspective
			}
		}
	}

	// Clear the httpOnly cookie by setting it with negative max age
	c.SetCookie("refresh_token", "", 0, "/", "", true, true)

	// Also clear any access token cookie if it exists
	c.SetCookie("access_token", "", 0, "/", "", true, true)

	c.JSON(http.StatusOK, gin.H{
		"message": "Logged out successfully",
	})
}

// hashToken creates a SHA-256 hash of the token for database lookup
func hashToken(token string) string {
	hash := sha256.Sum256([]byte(token))
	return hex.EncodeToString(hash[:])
}

// passwordAuthDisabled rejects password-based auth requests (signup, login,
// password reset) when the instance is configured as SSO-only via
// disable_password_auth (#438).
func passwordAuthDisabled() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
			"error": "Password authentication is disabled on this instance. Please sign in with SSO.",
		})
	}
}

func Routes(router *gin.Engine, h *Handler, jwtAuth *jwt.GinJWTMiddleware, multiAuthMiddleware *auth.MultiAuthMiddleware, limiter *limiter.Limiter, cfg *config.Config) {

	userRoutes := router.Group("api/v1/users")
	userRoutes.Use(multiAuthMiddleware.MiddlewareFunc(), utils.RateLimitMiddleware(limiter))
	{
		userRoutes.GET("/", h.GetAllUsers())
		userRoutes.GET("/profile", h.GetUserProfile)
		userRoutes.PUT("", h.UpdateUserDetails)
		userRoutes.POST("/tokens", h.CreateLongLivedToken)
		userRoutes.GET("/tokens", h.GetAllUserToken)
		userRoutes.DELETE("/tokens/:id", h.DeleteUserToken)
		userRoutes.PUT("/webhook", h.setWebhook)
		userRoutes.PUT("/targets", h.UpdateNotificationTarget)
		userRoutes.PUT("change_password", h.updateUserPasswordLoggedInOnly)
		userRoutes.POST("profile_photo", h.updateProfilePhoto)
		userRoutes.GET("storage", h.getStorageUsage)
		userRoutes.POST("/logout", h.logout) // Logout endpoint to clear cookies and expire refresh tokens

		// MFA endpoints
		userRoutes.GET("/mfa/status", h.getMFAStatus)
		userRoutes.POST("/mfa/setup", h.setupMFA)
		userRoutes.POST("/mfa/confirm", h.confirmMFA)
		userRoutes.POST("/mfa/disable", h.disableMFA)
		// userRoutes.POST("/mfa/regenerate-backup-codes", h.regenerateBackupCodes)

		// Account deletion endpoints
		userRoutes.POST("/delete/check", h.checkAccountDeletion)
		userRoutes.DELETE("/delete", h.deleteAccount)

		// Child user management endpoints
		userRoutes.POST("/subaccounts", h.createChildUser)
		userRoutes.GET("/subaccounts", h.getChildUsers)
		userRoutes.PUT("/subaccounts/password", h.updateChildPassword)
		userRoutes.PUT("/subaccounts/shift", h.updateCrewShift)
		userRoutes.PUT("/subaccounts/role", h.updateCrewRole)
		userRoutes.PUT("/subaccounts/email", h.updateCrewEmail)
		userRoutes.PUT("/subaccounts/rank", h.updateCrewRank)
		userRoutes.PUT("/subaccounts/qualifications", h.updateCrewQuals)
		userRoutes.PUT("/subaccounts/hire-date", h.updateHireDate)
		userRoutes.PUT("/subaccounts/union", h.updateUnionMember)
		userRoutes.DELETE("/subaccounts/:id", h.deleteChildUser)
	}

	// Create new auth handler for enhanced token management
	authHandler := auth.NewAuthHandler(h.tokenService, h.userRepo, jwtAuth, h.mfaService)

	authRoutes := router.Group("api/v1/auth")
	authRoutes.Use(utils.RateLimitMiddleware(limiter))
	{
		authRoutes.POST("/:provider/callback", h.thirdPartyAuthCallback)
		authRoutes.POST("refresh", authHandler.RefreshTokenHandler) // Changed from GET to POST
		authRoutes.POST("logout", authHandler.LogoutHandler)        // New logout endpoint
		authRoutes.POST("mfa/verify", h.verifyMFA)                  // Add MFA verification endpoint

		// Password-based auth (signup, login, password reset). When
		// disable_password_auth is set the instance is SSO-only, so these
		// routes are guarded and reject with 403 (#438).
		pwAuth := authRoutes.Group("")
		if cfg.DisablePasswordAuth {
			pwAuth.Use(passwordAuthDisabled())
		}
		pwAuth.POST("/", h.signUp)
		pwAuth.POST("login", authHandler.EnhancedLoginHandler) // Enhanced login with refresh tokens
		pwAuth.POST("login/legacy", jwtAuth.LoginHandler)      // Legacy login for backward compatibility
		pwAuth.POST("reset", h.resetPassword)
		pwAuth.POST("password", h.updateUserPassword)
	}

	// Protected auth routes (require JWT)
	protectedAuthRoutes := router.Group("api/v1/auth")
	protectedAuthRoutes.Use(jwtAuth.MiddlewareFunc(), utils.RateLimitMiddleware(limiter))
	{
		protectedAuthRoutes.POST("revoke-all", authHandler.RevokeAllHandler) // New revoke all endpoint
	}
}
