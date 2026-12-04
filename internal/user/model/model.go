package user

import (
	"errors"
	"strings"
	"time"

	cModel "donetick.com/core/internal/circle/model"
	nModel "donetick.com/core/internal/notifier/model"
)

type User struct {
	ID          int              `json:"id" gorm:"primary_key"`                                                      // Unique identifier
	DisplayName string           `json:"displayName" gorm:"column:display_name"`                                     // Display name
	Username    string           `json:"username" gorm:"column:username;unique"`                                     // Username (unique)
	Email       string           `json:"email" gorm:"column:email;uniqueIndex:idx_email_not_null,where:email != ''"` // Email (unique when not empty, allows empty for child users)
	Provider    AuthProviderType `json:"provider" gorm:"column:provider"`                                            // Provider
	Password    string           `json:"-" gorm:"column:password"`                                                   // Password
	CircleID    int              `json:"circleID" gorm:"column:circle_id"`                                           // Circle ID
	ChatID      int64            `json:"chatID" gorm:"column:chat_id"`                                               // Telegram chat ID
	Image       string           `json:"image" gorm:"column:image"`                                                  // Image
	Timezone    string           `json:"timezone" gorm:"column:timezone"`                                            // Timezone
	// CrewTAK: which crew group the person belongs to (A, B, C, OPS, CHIEF;
	// empty when not set). Shown under their name on profiles.
	CrewShift string `json:"crewShift" gorm:"column:crew_shift;default:''"`
	// CrewTAK: rank (one of CrewRanks; empty when not set).
	CrewRank string `json:"crewRank" gorm:"column:crew_rank;default:''"`
	// CrewTAK: qualifications (seats the person can fill), stored as a
	// comma-separated list of CrewQualifications codes in canonical order.
	CrewQuals string `json:"crewQuals" gorm:"column:crew_quals;default:''"`
	// CrewTAK: hire date as YYYY-MM-DD (empty when not set). Drives seniority.
	HireDate string `json:"hireDate" gorm:"column:hire_date;default:''"`
	// CrewTAK: union member (IAFF). Only union members see the IAFF Union
	// module. Set on Settings → Crew Users; off by default.
	UnionMember bool `json:"unionMember" gorm:"column:union_member;default:false;not null"`
	// Parent-Child relationship fields
	ParentUserID *int     `json:"parentUserId,omitempty" gorm:"column:parent_user_id;index"`
	UserType     UserType `json:"userType" gorm:"column:user_type;default:0"`
	// MFA fields
	MFAEnabled      bool      `json:"mfaEnabled" gorm:"column:mfa_enabled;default:false;not null"`    // MFA enabled status
	MFASecret       string    `json:"-" gorm:"column:mfa_secret;type:text"`                           // TOTP secret (hidden from JSON)
	MFABackupCodes  string    `json:"-" gorm:"column:mfa_backup_codes;type:text"`                     // JSON array of backup codes
	MFARecoveryUsed string    `json:"-" gorm:"column:mfa_recovery_codes_used;type:text;default:'[]'"` // JSON array of used recovery codes
	CreatedAt       time.Time `json:"created_at" gorm:"column:created_at"`                            // Created at
	UpdatedAt       time.Time `json:"updated_at" gorm:"column:updated_at"`                            // Updated at
	Disabled        bool      `json:"disabled" gorm:"column:disabled"`                                // Disabled
	// Email    string `json:"email" gorm:"column:email"`       // Email
	CustomerID              *string                `gorm:"column:customer_id;<-:false"`                      // read only column
	Subscription            *string                `json:"subscription" gorm:"column:subscription;<-:false"` // read only column
	Expiration              *time.Time             `json:"expiration" gorm:"column:expiration;<-:false"`     // read only column
	UserNotificationTargets UserNotificationTarget `json:"notification_target" gorm:"foreignKey:UserID;references:ID"`
}
type UserDetails struct {
	User
	WebhookURL *string `json:"webhookURL" gorm:"column:webhook_url;<-:false"` // read only column
}

type UserPasswordReset struct {
	ID             int       `gorm:"column:id"`
	UserID         int       `gorm:"column:user_id"`
	Email          string    `gorm:"column:email"`
	Token          string    `gorm:"column:token"`
	ExpirationDate time.Time `gorm:"column:expiration_date"`
}

type APIToken struct {
	ID        int       `json:"id" gorm:"primary_key"`              // Unique identifier
	Name      string    `json:"name" gorm:"column:name"`            // Name (display only, not unique)
	UserID    int       `json:"userId" gorm:"column:user_id;index"` // Index on userID
	Token     string    `json:"token" gorm:"column:token;index"`    // Index on token
	Prefix    *string   `json:"prefix" gorm:"column:prefix"`        // Token format/type marker, e.g. "dt_"
	Suffix    *string   `json:"suffix" gorm:"column:suffix"`        // Last few chars of the token, for masked display
	CreatedAt time.Time `json:"createdAt" gorm:"column:created_at"`
}

const APITokenPrefix = "dt_"

func BuildFullToken(prefix, body string) string {
	return prefix + body
}

type UserNotificationTarget struct {
	UserID    int                         `json:"userId" gorm:"column:user_id;index;primaryKey"` // Index on userID
	Type      nModel.NotificationPlatform `json:"type" gorm:"column:type"`                       // Type
	TargetID  string                      `json:"target_id" gorm:"column:target_id"`             // Target ID
	CreatedAt time.Time                   `json:"-" gorm:"column:created_at"`
}

// UserDeviceToken represents FCM/push notification tokens for user devices
type UserDeviceToken struct {
	ID           int       `json:"id" gorm:"primaryKey;autoIncrement"`                                             // Primary key
	UserID       int       `json:"userId" gorm:"column:user_id;not null;uniqueIndex:idx_user_device"`              // User ID
	Token        string    `json:"-" gorm:"column:token;not null"`                                                 // FCM token (unique across system)
	DeviceID     string    `json:"deviceId" gorm:"column:device_id;type:varchar(255);uniqueIndex:idx_user_device"` // Device identifier
	Platform     string    `json:"platform" gorm:"column:platform;type:varchar(10)"`                               // ios, android
	AppVersion   string    `json:"appVersion,omitempty" gorm:"column:app_version;type:varchar(50)"`                // App version
	DeviceModel  string    `json:"deviceModel,omitempty" gorm:"column:device_model;type:varchar(100)"`             // Device model
	IsActive     bool      `json:"isActive" gorm:"column:is_active;default:true;not null;index:idx_user_active"`   // Active status
	LastActiveAt time.Time `json:"lastActiveAt,omitempty" gorm:"column:last_active_at"`                            // Last active timestamp
	CreatedAt    time.Time `json:"createdAt" gorm:"column:created_at"`                                             // Created timestamp

	// Donetick Bridge sync state (see ../../bridge). Nil/empty
	// when Bridge is disabled or this device has never been registered
	// with it. BridgeDeviceID is Bridge's opaque per-device UUID -- never
	// a raw FCM token or fingerprint.
	BridgeDeviceID     *string    `json:"-" gorm:"column:bridge_device_id;type:varchar(64)"`
	BridgeRegisteredAt *time.Time `json:"-" gorm:"column:bridge_registered_at"`
	// BridgeSyncStatus is a small sanitized category, not a message: one
	// of "" (never attempted), "synced", "disabled", "unavailable",
	// "unauthorized", "device_limit_reached", "validation_error",
	// "rate_limited", "conflict", "not_found", "unknown". See
	// internal/bridge.ErrorCategory -- keep these two enums in sync.
	BridgeSyncStatus string `json:"-" gorm:"column:bridge_sync_status;type:varchar(32)"`
}
type AuthProviderType int

const (
	AuthProviderDonetick AuthProviderType = iota
	AuthProviderOAuth2
	AuthProviderGoogle
	AuthProviderApple
)

type UserType int

const (
	UserTypeParent UserType = iota
	UserTypeChild
)

// MFASession represents a temporary session during MFA verification
type MFASession struct {
	ID           int       `json:"id" gorm:"primary_key;auto_increment"`
	SessionToken string    `json:"sessionToken" gorm:"column:session_token;type:varchar(255);unique;not null;index"`
	UserID       int       `json:"userId" gorm:"column:user_id;not null;index"`
	AuthMethod   string    `json:"authMethod" gorm:"column:auth_method;type:varchar(50);not null"` // 'local', 'google', 'oauth2'
	Verified     bool      `json:"verified" gorm:"column:verified;default:false;not null"`
	CreatedAt    time.Time `json:"createdAt" gorm:"column:created_at;not null"`
	ExpiresAt    time.Time `json:"expiresAt" gorm:"column:expires_at;not null;index"`
	UserData     string    `json:"-" gorm:"column:user_data;type:text"` // JSON data to complete auth after MFA
}

// UserSession represents refresh tokens for JWT authentication with rotation
type UserSession struct {
	ID        string     `json:"id" gorm:"primaryKey;type:varchar(36)"`                                // UUID primary key
	UserID    int        `json:"userId" gorm:"column:user_id;not null;index"`                          // User ID foreign key
	TokenHash string     `json:"-" gorm:"column:token_hash;type:varchar(255);unique;not null;index"`   // Hashed refresh token
	FamilyID  string     `json:"-" gorm:"column:family_id;type:varchar(36);not null;index"`            // Token family for rotation tracking
	CreatedAt time.Time  `json:"createdAt" gorm:"column:created_at;not null"`                          // Creation timestamp
	ExpiresAt time.Time  `json:"expiresAt" gorm:"column:expires_at;not null;index"`                    // Expiration timestamp
	UsedAt    *time.Time `json:"-" gorm:"column:used_at"`                                              // When token was used (for reuse detection)
	RevokedAt *time.Time `json:"-" gorm:"column:revoked_at"`                                           // When token was revoked
	User      User       `json:"-" gorm:"foreignKey:UserID;references:ID;constraint:OnDelete:CASCADE"` // User relationship
}

// MFASetupResponse represents the response when setting up MFA
type MFASetupResponse struct {
	Secret      string   `json:"secret"`
	QRCodeURL   string   `json:"qrCodeUrl"`
	BackupCodes []string `json:"backupCodes"`
}

// MFAVerifyRequest represents a request to verify MFA code
type MFAVerifyRequest struct {
	Code         string `json:"code" binding:"required"`
	SessionToken string `json:"sessionToken,omitempty"` // For login flow
}

func (u User) IsPlusMember() bool {
	// For child users, they inherit parent's subscription status
	// Note: This method signature cannot be changed to accept a repository parameter
	// The actual parent subscription check should be implemented at the service layer
	if u.UserType == UserTypeChild && u.ParentUserID != nil {
		// Child users will need their subscription status checked via the parent user
		// This is a placeholder - the actual check should be done in the service layer
		return false // Will be properly implemented in service layer
	}

	// For parent users, check their own subscription
	if u.Expiration != nil {
		return u.Expiration.After(time.Now().UTC())
	}

	return false
}

func (u User) IsAdminOrManager(circleUsers []*cModel.UserCircleDetail) bool {
	for _, cu := range circleUsers {
		if cu.UserID == u.ID {
			return cu.Role == cModel.UserRoleAdmin || cu.Role == cModel.UserRoleManager
		}
	}
	return false
}

// Parent-Child relationship helper methods

// IsParent returns true if the user is a parent user
func (u User) IsParent() bool {
	return u.UserType == UserTypeParent
}

// IsChild returns true if the user is a child user
func (u User) IsChild() bool {
	return u.UserType == UserTypeChild
}

// HasParent returns true if the user has a parent (is a child with valid parent ID)
func (u User) HasParent() bool {
	return u.UserType == UserTypeChild && u.ParentUserID != nil
}

// GetParentUserID returns the parent user ID if this is a child user
func (u User) GetParentUserID() *int {
	if u.UserType == UserTypeChild {
		return u.ParentUserID
	}
	return nil
}

// GenerateChildUsername creates a username for a child user based on parent username
func GenerateChildUsername(parentUsername, childName string) string {
	return parentUsername + "_" + childName
}

// IsValidChildUsername checks if a username follows the parent_child pattern
func IsValidChildUsername(username string) bool {
	parts := strings.Split(username, "_")
	return len(parts) >= 2
}

// ExtractParentUsernameFromChild extracts parent username from child username
func ExtractParentUsernameFromChild(childUsername string) string {
	parts := strings.Split(childUsername, "_")
	if len(parts) >= 2 {
		return strings.Join(parts[:len(parts)-1], "_")
	}
	return ""
}

// ValidateChildUser validates a child user before creation
func (u User) ValidateChildUser() error {
	if u.UserType != UserTypeChild {
		return nil // Not a child user, no validation needed
	}

	// Child user must have a parent
	if u.ParentUserID == nil {
		return errors.New("child user must have a parent user ID")
	}

	// CrewTAK: crew logins use plain usernames (no parent_ prefix).
	if strings.TrimSpace(u.Username) == "" {
		return errors.New("username is required")
	}

	// Email is optional for child users (can be empty)
	// Password is required for child users
	if u.Password == "" {
		return errors.New("child user must have a password")
	}

	return nil
}

// ValidateParentUser validates a parent user before creation
func (u User) ValidateParentUser() error {
	if u.UserType != UserTypeParent {
		return nil // Not a parent user, no validation needed
	}

	// Parent user should not have a parent
	if u.ParentUserID != nil {
		return errors.New("parent user cannot have a parent user ID")
	}

	// Parent user must have an email for authentication and subscription management
	if u.Email == "" {
		return errors.New("parent user must have an email")
	}

	return nil
}

// CrewTAK crew groups a user can belong to.
const (
	CrewShiftA     = "A"
	CrewShiftB     = "B"
	CrewShiftC     = "C"
	CrewShiftOps   = "OPS"
	CrewShiftChief = "CHIEF"
)

// NormalizeCrewShift returns the stored form of a crew shift ("" clears it)
// and whether it is one of the allowed values.
func NormalizeCrewShift(s string) (string, bool) {
	v := strings.ToUpper(strings.TrimSpace(s))
	switch v {
	case "", CrewShiftA, CrewShiftB, CrewShiftC, CrewShiftOps, CrewShiftChief:
		return v, true
	default:
		return "", false
	}
}

// CrewRanks are the ranks a person can hold, in display order. Keep in step
// with CREW_RANKS in the frontend's src/crewtak/crewRank.js.
var CrewRanks = []string{
	"PROBIE",
	"FIREFIGHTER",
	"DRIVER_OPERATOR",
	"ACTING_OFFICER",
	"CAPTAIN",
	"CHIEF",
	"OPS",
	"OPS_LEAD",
}

// CrewQualifications are the seats a person can be qualified to fill, in
// display order. Keep in step with CREW_QUALIFICATIONS in the frontend's
// src/crewtak/crewRank.js.
var CrewQualifications = []string{
	"ARFF_FF",
	"DO_ARFF",
	"DO_PUMPER",
	"ACTING_OFFICER",
	"CAPTAIN",
	"CHIEF",
	"EMT",
}

// NormalizeCrewRank returns the stored form of a rank ("" clears it) and
// whether it is one of CrewRanks.
func NormalizeCrewRank(s string) (string, bool) {
	v := strings.ToUpper(strings.TrimSpace(s))
	if v == "" {
		return "", true
	}
	for _, r := range CrewRanks {
		if v == r {
			return v, true
		}
	}
	return "", false
}

// NormalizeCrewQuals turns a list of qualification codes into the stored
// comma-separated form: upper-cased, duplicates dropped, in CrewQualifications
// order. An empty list clears it. Returns false if any code is unknown.
func NormalizeCrewQuals(quals []string) (string, bool) {
	want := map[string]bool{}
	for _, q := range quals {
		v := strings.ToUpper(strings.TrimSpace(q))
		if v == "" {
			continue
		}
		known := false
		for _, k := range CrewQualifications {
			if v == k {
				known = true
				break
			}
		}
		if !known {
			return "", false
		}
		want[v] = true
	}
	out := []string{}
	for _, k := range CrewQualifications {
		if want[k] {
			out = append(out, k)
		}
	}
	return strings.Join(out, ","), true
}

// SplitCrewQuals turns the stored comma-separated qualifications back into a
// list (never nil, so it serialises as []).
func SplitCrewQuals(stored string) []string {
	out := []string{}
	for _, q := range strings.Split(stored, ",") {
		if q = strings.TrimSpace(q); q != "" {
			out = append(out, q)
		}
	}
	return out
}

// NormalizeHireDate checks a hire date typed as YYYY-MM-DD ("" clears it).
// Dates before 1950 or more than a year ahead are rejected as typos.
func NormalizeHireDate(s string) (string, bool) {
	v := strings.TrimSpace(s)
	if v == "" {
		return "", true
	}
	d, err := time.Parse("2006-01-02", v)
	if err != nil {
		return "", false
	}
	if d.Year() < 1950 || d.After(time.Now().AddDate(1, 0, 0)) {
		return "", false
	}
	return d.Format("2006-01-02"), true
}
