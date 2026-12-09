package schedule

import (
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeSender struct {
	mu   sync.Mutex
	sent []string
	done chan struct{}
}

func (f *fakeSender) SendNotice(to, subject, body string) error {
	f.mu.Lock()
	f.sent = append(f.sent, to+"|"+subject+"|"+body)
	f.mu.Unlock()
	f.done <- struct{}{}
	return nil
}

func TestCheckTop(t *testing.T) {
	db := importTestDB(t)
	addLogin(t, db, 1, "apsadmin", "", "", "", 0)
	addLogin(t, db, 2, "amy", "Amy", "amy@example.com", "A", 1)
	addLogin(t, db, 3, "bob", "Bob", "", "B", 1)
	fake := &fakeSender{done: make(chan struct{}, 4)}
	m := &mailer{send: fake, ready: true, appHost: "https://crewtak.example"}
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	add := func(user, minutes int, test bool) {
		t.Helper()
		if err := db.Create(&OTEntry{CircleID: 7, UserID: user, WorkDate: "2026-12-01", Minutes: minutes, Kind: "OT", IsTest: test}).Error; err != nil {
			t.Fatal(err)
		}
	}
	check := func(wantName, wantStatus string) *ForceTopLog {
		t.Helper()
		row, err := CheckTop(db, m, 7, now)
		if err != nil {
			t.Fatal(err)
		}
		if wantName == "" {
			if row != nil {
				t.Fatalf("unexpected new #1 %s", row.Name)
			}
			return nil
		}
		if row == nil || row.Name != wantName || row.EmailStatus != wantStatus {
			t.Fatalf("got %+v, want %s / %s", row, wantName, wantStatus)
		}
		return row
	}

	waitSent := func(id int) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			var got ForceTopLog
			db.First(&got, id)
			if got.EmailStatus == emailSent {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("status still %q", got.EmailStatus)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}

	// The first row is the starting point and sends nothing. Tie at 0 h: by name.
	check("Amy", emailStart)
	check("", "")

	// Test entries never move #1.
	add(2, 30*60, true)
	check("", "")

	// Email is off by default.
	add(2, 10*60, false)
	r := check("Bob", emailOff)
	if r.PrevName != "Amy" || r.PrevMinutes != 600 || r.Minutes != 0 {
		t.Errorf("previous: %+v", r)
	}

	// Switched on: the new #1 gets one email.
	if err := db.Create(&ScheduleSettings{CircleID: 7, EmailTop: true}).Error; err != nil {
		t.Fatal(err)
	}
	add(3, 20*60, false)
	r = check("Amy", emailSending)
	select {
	case <-fake.done:
	case <-time.After(5 * time.Second):
		t.Fatal("email not sent")
	}
	fake.mu.Lock()
	if len(fake.sent) != 1 || !strings.HasPrefix(fake.sent[0], "amy@example.com|Force list: you are now #1|") ||
		!strings.Contains(fake.sent[0], "Total OT hours in 2026: 10") || !strings.Contains(fake.sent[0], "https://crewtak.example/schedule") {
		t.Errorf("sent: %q", fake.sent)
	}
	fake.mu.Unlock()
	waitSent(r.ID)

	// No email on file.
	add(2, 20*60, false)
	check("Bob", emailNoAddress)

	// Server without email settings.
	m.ready = false
	add(3, 20*60, false)
	check("Amy", "not sent: the server has no email settings")
	m.ready = true

	// 1 Jan: everyone back to 0, a new row for the new year.
	now = time.Date(2027, 1, 1, 0, 30, 0, 0, time.UTC)
	r = check("Amy", emailSending)
	<-fake.done
	waitSent(r.ID)
	if r.Year != 2027 || r.PrevName != "Amy" || r.PrevMinutes != 0 {
		t.Errorf("new year row: %+v", r)
	}

	var n int64
	db.Model(&ForceTopLog{}).Count(&n)
	if n != 6 {
		t.Errorf("log rows: %d, want 6", n)
	}
}
