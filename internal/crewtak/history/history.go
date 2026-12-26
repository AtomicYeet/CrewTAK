// Package history is the Shift History module (/history): a read-only record
// of each 48-hour shift, made when it ends at 07:00.
//
// A shift is one Record plus one Entry for each thing that happened: who
// carried each phone (and when), each watch, rig, the crew officer, dinner,
// AWS events, Regulated Garbage and OT. Entries keep the user id as well as
// the name at the time, so questions like "how often has X had the 3a – 7a
// watch" are a plain count over crewtak_shift_entries.
//
//   - Recording runs on the server every minute, so it happens with no screen
//     open; a shift missed while the server was down is recorded when it's
//     back. AWS events are only deleted once their shift is recorded.
//   - The first time it runs, earlier shifts are filled in from the
//     assignments still stored for them (Backfilled). AWS events weren't kept
//     back then, and only the last holder of each phone is known.
//   - Two things can still catch up after a shift ends: OT, which is usually
//     logged later, and an arrival's Done when it carried over the change.
//   - Nothing here can be edited; there are no write endpoints.
package history

import (
	"context"
	"log"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	auth "donetick.com/core/internal/auth"
	"donetick.com/core/internal/crewtak/garbage"
	"donetick.com/core/internal/crewtak/resources"
	"donetick.com/core/internal/crewtak/schedule"
	"donetick.com/core/internal/crewtak/shiftinfo"
	"github.com/gin-gonic/gin"
	"go.uber.org/fx"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Record is one crew's 48-hour shift.
type Record struct {
	ID         int       `json:"id" gorm:"primary_key"`
	CircleID   int       `json:"-" gorm:"column:circle_id;not null;uniqueIndex:idx_crewtak_shift_record"`
	Tour       string    `json:"tour" gorm:"column:tour;size:10;not null;uniqueIndex:idx_crewtak_shift_record"` // first day
	Shift      string    `json:"shift" gorm:"column:shift;size:4;not null"`                                     // A, B or C
	StartAt    time.Time `json:"startAt" gorm:"column:start_at"`
	EndAt      time.Time `json:"endAt" gorm:"column:end_at"`
	Backfilled bool      `json:"backfilled" gorm:"column:backfilled;not null;default:false"`
	RecordedAt time.Time `json:"recordedAt" gorm:"column:recorded_at"`
	Search     string    `json:"-" gorm:"column:search;type:text"`
}

func (Record) TableName() string { return "crewtak_shift_records" }

// Kinds of entry.
const (
	KindOfficer = "officer"
	KindPhone   = "phone"
	KindWatch   = "watch" // the overnight watch / sleep blocks
	KindRig     = "rig"
	KindDinner  = "dinner" // someone cooking, or (no person) what was cooked
	KindAWS     = "aws"
	KindGarbage = "garbage"
	KindOT      = "ot"
)

// Words each kind can also be found by.
var kindWords = map[string]string{
	KindOfficer: "crew officer",
	KindPhone:   "phone",
	KindWatch:   "watch sleep block",
	KindRig:     "rig",
	KindDinner:  "dinner cook",
	KindAWS:     "aws",
	KindGarbage: "regulated garbage",
	KindOT:      "overtime",
}

// Entry is one thing that happened on a shift.
type Entry struct {
	ID       int        `json:"id" gorm:"primary_key"`
	CircleID int        `json:"-" gorm:"column:circle_id;not null;index"`
	RecordID int        `json:"-" gorm:"column:record_id;not null;index"`
	Kind     string     `json:"kind" gorm:"column:kind;size:12;not null;index"`
	Day      int        `json:"day" gorm:"column:day"`           // 1 or 2; 0 = the whole shift
	Slot     string     `json:"slot" gorm:"column:slot;size:40"` // phone.ff1, sleep.1.0, company.5181, a door key, OT kind
	Label    string     `json:"label" gorm:"column:label;size:80"`
	UserID   *int       `json:"userId" gorm:"column:user_id;index"`
	Name     string     `json:"name" gorm:"column:name;size:150"`
	Note     string     `json:"note" gorm:"column:note;size:255"`
	StartAt  *time.Time `json:"startAt" gorm:"column:start_at"`
	EndAt    *time.Time `json:"endAt" gorm:"column:end_at"`
	Minutes  int        `json:"minutes" gorm:"column:minutes"` // OT
	RefID    int        `json:"-" gorm:"column:ref_id;index"`  // the garbage arrival or OT entry it came from
	Search   string     `json:"-" gorm:"column:search;type:text"`

	File *garbage.FileView `json:"file,omitempty" gorm:"-"`
}

func (Entry) TableName() string { return "crewtak_shift_entries" }

// State marks when a crew's history started recording; shifts that ended
// before that are filled in from what was still stored.
type State struct {
	CircleID  int       `gorm:"column:circle_id;primaryKey;autoIncrement:false"`
	StartedAt time.Time `gorm:"column:started_at"`
}

func (State) TableName() string { return "crewtak_shift_history" }

type Handler struct {
	db      *gorm.DB
	garbage *garbage.Handler
	syncing sync.Mutex // two people opening the page at once mustn't add OT twice
}

func NewHandler(db *gorm.DB, g *garbage.Handler) *Handler {
	return &Handler{db: db, garbage: g}
}

func ptr[T any](v T) *T { return &v }

func (e *Entry) index() {
	day := ""
	if e.Day > 0 {
		day = "Day " + strconv.Itoa(e.Day)
	}
	e.Search = searchText(kindWords[e.Kind], day, e.Label, e.Name, e.Note)
}

// --- building one shift ----------------------------------------------------------

var pairSlot = regexp.MustCompile(`^(company\.(\d+)|dinner\.([12]))\.u\d+$`)

// build collects a shift's entries (OT is added by syncOT).
func build(db *gorm.DB, circleID int, tour string, start, end time.Time) ([]Entry, error) {
	var slots []shiftinfo.Slot
	if err := db.Where("circle_id = ? AND tour = ?", circleID, tour).Order("slot").Find(&slots).Error; err != nil {
		return nil, err
	}
	var changes []shiftinfo.PhoneChange
	if err := db.Where("circle_id = ? AND tour = ?", circleID, tour).Order("id").Find(&changes).Error; err != nil {
		return nil, err
	}
	ids := []int{}
	last := map[string]*int{}
	for _, s := range slots {
		last[s.Slot] = s.UserID
		if s.UserID != nil {
			ids = append(ids, *s.UserID)
		}
	}
	byPhone := map[string][]change{}
	for _, ch := range changes {
		byPhone[ch.Slot] = append(byPhone[ch.Slot], change{user: ch.UserID, at: ch.At})
		if ch.UserID != nil {
			ids = append(ids, *ch.UserID)
		}
	}
	names := resources.UserNames(db, ids)
	name := func(id int) string {
		if n := names[id]; n != "" {
			return n
		}
		return "Former crew member"
	}

	out := []Entry{}
	add := func(e Entry) { out = append(out, e) }
	person := func(kind string, day int, slot, label string, id int) Entry {
		return Entry{Kind: kind, Day: day, Slot: slot, Label: label, UserID: ptr(id), Name: name(id)}
	}

	if id := last["officer"]; id != nil {
		add(person(KindOfficer, 0, "officer", "Crew Officer", *id))
	}
	for _, slot := range phoneOrder {
		hs := holds(byPhone[slot], end)
		for _, h := range hs {
			e := person(KindPhone, 0, slot, phoneLabels[slot], h.user)
			e.StartAt, e.EndAt = ptr(h.from.UTC()), ptr(h.to.UTC())
			add(e)
		}
		if id := last[slot]; len(byPhone[slot]) == 0 && id != nil {
			add(person(KindPhone, 0, slot, phoneLabels[slot], *id))
		}
	}
	for _, s := range slots {
		parts := strings.Split(s.Slot, ".")
		switch {
		case parts[0] == "sleep" && len(parts) == 3 && s.UserID != nil:
			day, _ := strconv.Atoi(parts[1])
			add(person(KindWatch, day, s.Slot, watchLabels[parts[2]], *s.UserID))
		case s.Note != nil && *s.Note != "" && len(parts) == 3 && parts[0] == "dinner":
			day, _ := strconv.Atoi(parts[1])
			add(Entry{Kind: KindDinner, Day: day, Slot: "dinner." + parts[1], Label: "Dinner", Note: *s.Note})
		case s.UserID != nil:
			m := pairSlot.FindStringSubmatch(s.Slot)
			if m == nil {
				continue
			}
			if m[2] != "" {
				label := rigLabels[m[2]]
				if label == "" {
					label = m[2]
				}
				add(person(KindRig, 0, m[1], label, *s.UserID))
			} else {
				day, _ := strconv.Atoi(m[3])
				add(person(KindDinner, day, m[1], "Dinner", *s.UserID))
			}
		}
	}

	dayOf := func(t time.Time) int {
		if t.Before(start.AddDate(0, 0, 1)) {
			return 1 // running since before the shift counts as Day 1, as on the board
		}
		return 2
	}
	var events []shiftinfo.AWSEvent
	if err := db.Where("circle_id = ?", circleID).Find(&events).Error; err != nil {
		return nil, err
	}
	sort.SliceStable(events, func(i, j int) bool { return events[i].StartAt.Before(events[j].StartAt) })
	var doors map[string]string
	for _, ev := range events {
		if !ev.EndAt.After(start) || !ev.StartAt.Before(end) {
			continue
		}
		if doors == nil {
			var err error
			if doors, err = shiftinfo.AWSDoorNames(db, circleID); err != nil {
				return nil, err
			}
		}
		label := doors[ev.Door]
		if label == "" {
			label = ev.Door
		}
		add(Entry{Kind: KindAWS, Day: dayOf(ev.StartAt), Slot: ev.Door, Label: label,
			StartAt: ptr(ev.StartAt.UTC()), EndAt: ptr(ev.EndAt.UTC()), RefID: ev.ID})
	}

	arrivals, err := garbage.Arrivals(db, circleID)
	if err != nil {
		return nil, err
	}
	hours, err := garbage.DoneAfter(db, circleID)
	if err != nil {
		return nil, err
	}
	for _, a := range arrivals {
		if a.ArrivalAt.Before(start) || !a.ArrivalAt.Before(end) {
			continue
		}
		e := Entry{Kind: KindGarbage, Day: dayOf(a.ArrivalAt), Label: a.Origin, Note: a.Note,
			StartAt: ptr(a.ArrivalAt.UTC()), RefID: a.ID}
		setDone(&e, a, hours, resources.UserNames(db, []int{a.DoneBy}))
		add(e)
	}
	return out, nil
}

func setDone(e *Entry, a garbage.Arrival, hours int, names map[int]string) {
	at, tapped := a.Done(hours)
	e.EndAt, e.UserID, e.Name = ptr(at.UTC()), nil, ""
	if tapped {
		e.UserID, e.Name = ptr(a.DoneBy), names[a.DoneBy]
	}
}

// record saves one finished shift and says whether it did. When filling in
// from before the history started (backfilled), shifts with nothing in them
// are left out; so is anything stored under a date no crew came on.
func record(db *gorm.DB, circleID int, tour string, backfilled bool, now time.Time) (bool, error) {
	start, end, ok := shiftinfo.TourBounds(tour)
	if !ok {
		return false, nil
	}
	entries, err := build(db, circleID, tour, start, end)
	if err != nil {
		return false, err
	}
	if len(entries) == 0 && backfilled {
		return false, nil
	}
	shift := shiftinfo.ShiftFor(start)
	rec := Record{
		CircleID: circleID, Tour: tour, Shift: shift, StartAt: start.UTC(), EndAt: end.UTC(),
		Backfilled: backfilled, RecordedAt: now.UTC(),
		Search: searchText(shift+" Shift", dateText(start)),
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&rec).Error; err != nil {
			return err
		}
		return addEntries(tx, circleID, rec.ID, entries)
	})
	return err == nil, err
}

func addEntries(tx *gorm.DB, circleID, recordID int, entries []Entry) error {
	if len(entries) == 0 {
		return nil
	}
	for i := range entries {
		entries[i].CircleID, entries[i].RecordID = circleID, recordID
		entries[i].index()
	}
	return tx.CreateInBatches(&entries, 100).Error
}

// --- recording finished shifts ---------------------------------------------------

// RecordDue records every shift that has ended and isn't in the history yet,
// for every crew. Returns how many it recorded.
func RecordDue(db *gorm.DB, now time.Time) (int, error) {
	circles := map[int]bool{}
	for _, m := range []interface{}{&shiftinfo.Slot{}, &shiftinfo.AWSEvent{}, &garbage.Arrival{}, &State{}} {
		var ids []int
		if err := db.Model(m).Distinct().Pluck("circle_id", &ids).Error; err != nil {
			return 0, err
		}
		for _, id := range ids {
			circles[id] = true
		}
	}
	total := 0
	for id := range circles {
		n, err := recordCrew(db, id, now)
		total += n
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

func recordCrew(db *gorm.DB, circleID int, now time.Time) (int, error) {
	current, _ := shiftinfo.TourAt(now)
	state := State{CircleID: circleID, StartedAt: now.UTC()}
	res := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&state)
	if res.Error != nil {
		return 0, res.Error
	}
	if res.RowsAffected > 0 {
		// The shift under way: note who has each phone now.
		if err := shiftinfo.SeedPhoneLog(db, circleID, current); err != nil {
			return 0, err
		}
	} else if err := db.Where("circle_id = ?", circleID).First(&state).Error; err != nil {
		return 0, err
	}

	var stored, have []string
	if err := db.Model(&shiftinfo.Slot{}).Where("circle_id = ?", circleID).Distinct().Pluck("tour", &stored).Error; err != nil {
		return 0, err
	}
	if err := db.Model(&Record{}).Where("circle_id = ?", circleID).Pluck("tour", &have).Error; err != nil {
		return 0, err
	}
	done := map[string]bool{}
	for _, t := range have {
		done[t] = true
	}
	firstLive, _ := shiftinfo.TourAt(state.StartedAt)
	due := map[string]bool{}
	for _, t := range stored {
		if t < firstLive { // YYYY-MM-DD sorts by date
			due[t] = true
		}
	}
	for t := firstLive; t < current; {
		due[t] = true
		_, end, ok := shiftinfo.TourBounds(t)
		if !ok {
			break
		}
		t, _ = shiftinfo.TourAt(end)
	}
	tours := []string{}
	for t := range due {
		if !done[t] {
			tours = append(tours, t)
		}
	}
	sort.Strings(tours)
	recorded := 0
	for _, t := range tours {
		ok, err := record(db, circleID, t, t < firstLive, now)
		if err != nil {
			return recorded, err
		}
		if ok {
			recorded++
		}
	}
	// Everything that ended before this shift is recorded now.
	return recorded, shiftinfo.PurgeAWS(db, circleID, now)
}

const recordEvery = time.Minute

// StartRecording checks every minute whether a shift has ended.
func StartRecording(lc fx.Lifecycle, h *Handler) {
	ctx, cancel := context.WithCancel(context.Background())
	lc.Append(fx.Hook{
		OnStart: func(context.Context) error {
			go func() {
				ticker := time.NewTicker(recordEvery)
				defer ticker.Stop()
				for {
					select {
					case <-ctx.Done():
						return
					case <-ticker.C:
						n, err := RecordDue(h.db.WithContext(ctx), time.Now().UTC())
						if err != nil {
							log.Printf("crewtak: shift history: %v", err)
						} else if n > 0 {
							log.Printf("crewtak: recorded %d finished shift(s) in the shift history", n)
						}
					}
				}
			}()
			return nil
		},
		OnStop: func(context.Context) error {
			cancel()
			return nil
		},
	})
}

// --- catching up after a shift ends ----------------------------------------------

var otLabels = map[string]string{"OT": "OT", "OT_FORCED": "OT Forced", "HOLD": "Hold"}

// syncOT makes the recorded shifts' OT match the Schedule's OT log (test
// entries left out). Entries there are only ever added or deleted.
func syncOT(db *gorm.DB, circleID int) error {
	var records []Record
	if err := db.Where("circle_id = ?", circleID).Find(&records).Error; err != nil || len(records) == 0 {
		return err
	}
	byTour := map[string]int{}
	for _, r := range records {
		byTour[r.Tour] = r.ID
	}
	var logged []schedule.OTEntry
	if err := db.Where("circle_id = ? AND is_test = ?", circleID, false).Order("work_date, id").Find(&logged).Error; err != nil {
		return err
	}
	var have []Entry
	if err := db.Where("circle_id = ? AND kind = ?", circleID, KindOT).Find(&have).Error; err != nil {
		return err
	}
	recorded := map[int]bool{}
	for _, e := range have {
		recorded[e.RefID] = true
	}
	ids := []int{}
	live := map[int]bool{}
	missing := map[int][]schedule.OTEntry{}
	days := map[int]int{}
	for _, o := range logged {
		live[o.ID] = true
		d, err := time.ParseInLocation("2006-01-02", o.WorkDate, shiftinfo.StationLocation())
		if err != nil {
			continue
		}
		tour, day := shiftinfo.TourAt(d.Add(12 * time.Hour)) // workdays run 07:00–07:00
		if rec, ok := byTour[tour]; ok && !recorded[o.ID] {
			missing[rec] = append(missing[rec], o)
			days[o.ID] = day
			ids = append(ids, o.UserID)
		}
	}
	gone := []int{}
	for _, e := range have {
		if !live[e.RefID] {
			gone = append(gone, e.ID)
		}
	}
	if len(missing) == 0 && len(gone) == 0 {
		return nil
	}
	names := resources.UserNames(db, ids)
	return db.Transaction(func(tx *gorm.DB) error {
		if len(gone) > 0 {
			if err := tx.Where("circle_id = ? AND id IN ?", circleID, gone).Delete(&Entry{}).Error; err != nil {
				return err
			}
		}
		for rec, list := range missing {
			entries := []Entry{}
			for _, o := range list {
				label := otLabels[o.Kind]
				if label == "" {
					label = o.Kind
				}
				name := names[o.UserID]
				if name == "" {
					name = "Former crew member"
				}
				entries = append(entries, Entry{Kind: KindOT, Day: days[o.ID], Slot: o.Kind, Label: label,
					UserID: ptr(o.UserID), Name: name, Note: o.Note, Minutes: o.Minutes, RefID: o.ID})
			}
			if err := addEntries(tx, circleID, rec, entries); err != nil {
				return err
			}
		}
		return nil
	})
}

// syncGarbage updates Done on arrivals that carried over the last shift
// change. The longest an arrival can stay open is 48 hours.
func syncGarbage(db *gorm.DB, circleID int, now time.Time) error {
	var last Record
	res := db.Where("circle_id = ?", circleID).Order("tour DESC").Limit(1).Find(&last)
	if res.Error != nil || res.RowsAffected == 0 || now.Sub(last.EndAt) > 72*time.Hour {
		return res.Error
	}
	var entries []Entry
	if err := db.Where("record_id = ? AND kind = ?", last.ID, KindGarbage).Find(&entries).Error; err != nil || len(entries) == 0 {
		return err
	}
	arrivals, err := garbage.Arrivals(db, circleID)
	if err != nil {
		return err
	}
	hours, err := garbage.DoneAfter(db, circleID)
	if err != nil {
		return err
	}
	byID := map[int]garbage.Arrival{}
	for _, a := range arrivals {
		byID[a.ID] = a
	}
	for _, e := range entries {
		a, ok := byID[e.RefID]
		if !ok {
			continue
		}
		was, by := e.EndAt, e.Name
		setDone(&e, a, hours, resources.UserNames(db, []int{a.DoneBy}))
		if was != nil && was.Equal(*e.EndAt) && by == e.Name {
			continue
		}
		e.index()
		if err := db.Save(&e).Error; err != nil {
			return err
		}
	}
	return nil
}

// --- reading ---------------------------------------------------------------------

const pageSize = 20

func (h *Handler) catchUp(db *gorm.DB, circleID int) error {
	h.syncing.Lock()
	defer h.syncing.Unlock()
	if err := syncOT(db, circleID); err != nil {
		return err
	}
	return syncGarbage(db, circleID, time.Now().UTC())
}

type recordView struct {
	Record
	Entries []Entry `json:"entries"`
	// Matches are the entries the search found. Empty when the shift itself
	// matched (its date or crew), or with no search.
	Matches []int `json:"matches"`
}

// search returns a crew's shifts, newest first: those where every word is
// found in one entry (or in the shift's own date and crew). before pages back
// from a tour. total is the number of shifts, hits the number of entries.
func search(db *gorm.DB, circleID int, q, shift, before string) (list []recordView, total, hits int64, err error) {
	words := searchWords(q)
	base := func() *gorm.DB {
		tx := db.Table("crewtak_shift_records AS r").Where("r.circle_id = ?", circleID)
		if shift != "" {
			tx = tx.Where("r.shift = ?", shift)
		}
		if len(words) > 0 {
			tx = tx.Joins("LEFT JOIN crewtak_shift_entries AS e ON e.record_id = r.id")
			for _, w := range words { // only letters and digits, so no wildcards
				like := "% " + w + "%"
				tx = tx.Where("(r.search LIKE ? OR e.search LIKE ?)", like, like)
			}
		}
		return tx
	}
	if err = base().Distinct("r.id").Count(&total).Error; err != nil {
		return nil, 0, 0, err
	}
	page := base()
	if before != "" {
		page = page.Where("r.tour < ?", before)
	}
	var tours []string
	if err = page.Distinct("r.tour").Order("r.tour DESC").Limit(pageSize).Pluck("r.tour", &tours).Error; err != nil {
		return nil, 0, 0, err
	}
	list = []recordView{}
	if len(tours) == 0 {
		return list, total, 0, nil
	}
	if len(words) > 0 {
		// Entries found, leaving out shifts found by date or crew alone.
		own := []string{}
		args := []interface{}{}
		for _, w := range words {
			own = append(own, "r.search LIKE ?")
			args = append(args, "% "+w+"%")
		}
		if err = base().Where("NOT ("+strings.Join(own, " AND ")+")", args...).Count(&hits).Error; err != nil {
			return nil, 0, 0, err
		}
	}
	var records []Record
	if err = db.Where("circle_id = ? AND tour IN ?", circleID, tours).Order("tour DESC").Find(&records).Error; err != nil {
		return nil, 0, 0, err
	}
	ids := []int{}
	for _, r := range records {
		ids = append(ids, r.ID)
	}
	var entries []Entry
	if err = db.Where("record_id IN ?", ids).Order("id").Find(&entries).Error; err != nil {
		return nil, 0, 0, err
	}
	byRecord := map[int][]Entry{}
	for _, e := range entries {
		byRecord[e.RecordID] = append(byRecord[e.RecordID], e)
	}
	for _, r := range records {
		v := recordView{Record: r, Entries: byRecord[r.ID], Matches: []int{}}
		if v.Entries == nil {
			v.Entries = []Entry{}
		}
		left := []string{}
		for _, w := range words {
			if !hasWord(r.Search, w) {
				left = append(left, w)
			}
		}
		if len(left) > 0 {
			for _, e := range v.Entries {
				found := true
				for _, w := range left {
					found = found && hasWord(e.Search, w)
				}
				if found {
					v.Matches = append(v.Matches, e.ID)
				}
			}
		}
		list = append(list, v)
	}
	return list, total, hits, nil
}

func (h *Handler) list(c *gin.Context) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		c.JSON(401, gin.H{"error": "User not authenticated"})
		return
	}
	shift := strings.ToUpper(c.Query("shift"))
	if shift != "" && shift != "A" && shift != "B" && shift != "C" {
		c.JSON(400, gin.H{"error": "shift must be A, B or C"})
		return
	}
	db := h.db.WithContext(c)
	fail := func(err error) {
		log.Printf("crewtak: shift history: %v", err)
		c.JSON(500, gin.H{"error": "Error loading shift history"})
	}
	if err := h.catchUp(db, user.CircleID); err != nil {
		fail(err)
		return
	}
	list, total, hits, err := search(db, user.CircleID, c.Query("q"), shift, c.Query("before"))
	if err != nil {
		fail(err)
		return
	}
	refs := []int{}
	for _, r := range list {
		for _, e := range r.Entries {
			if e.Kind == KindGarbage {
				refs = append(refs, e.RefID)
			}
		}
	}
	files, err := h.garbage.Files(db, user.CircleID, refs)
	if err != nil {
		fail(err)
		return
	}
	for i := range list {
		for j := range list[i].Entries {
			if e := &list[i].Entries[j]; e.Kind == KindGarbage {
				e.File = files[e.RefID]
			}
		}
	}
	c.JSON(200, gin.H{"res": list, "total": total, "hits": hits, "more": len(list) == pageSize})
}

func Routes(r *gin.Engine, h *Handler, multiAuthMiddleware *auth.MultiAuthMiddleware) {
	register(r, h, multiAuthMiddleware.MiddlewareFunc())
}

func register(r *gin.Engine, h *Handler, authed gin.HandlerFunc) {
	g := r.Group("api/v1/crewtak/shift-history")
	g.Use(authed)
	g.GET("", h.list)
}
