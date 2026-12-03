// Command devserver runs POST /api/attendance locally for the Vite dev server
// (which proxies /api here).
//
//	go run ./cmd/devserver                      # talks to the real portal
//	go run ./cmd/devserver -fixture <file.html> # serves a saved dashboard for any login
//
// In fixture mode, a birthday of 01012000 simulates a wrong login.
package main

import (
	"context"
	"flag"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/dizziedbliss/meowance/pkg/api"
	"github.com/dizziedbliss/meowance/pkg/notes"
	"github.com/dizziedbliss/meowance/pkg/portal"
)

// fixture serves saved pages. The attendance list is one course's; it's served
// for every course code asked for.
type fixture struct{ dashboard, timetable, calendar, attendanceList, examHistory string }

func (f fixture) Fetch(ctx context.Context, usn string, dob time.Time, want portal.Extras) (*portal.Snapshot, error) {
	select {
	case <-time.After(600 * time.Millisecond): // feel like a real round trip
	case <-ctx.Done():
		return nil, portal.ErrPortalDown
	}
	if dob.Format("02012006") == "01012000" {
		return nil, portal.ErrBadLogin
	}
	d, err := portal.ParseDashboard(f.dashboard)
	if err != nil {
		return nil, err
	}
	if want.AllHistory { // like the real client: every course on the dashboard
		want.AllHistory = false
		for _, c := range d.Courses {
			want.History = append(want.History, c.Code)
		}
	}
	s := &portal.Snapshot{Dashboard: d, Asked: want}
	if want.Timetable && f.timetable != "" {
		s.Timetable = portal.ParseTimetable(f.timetable)
	}
	if want.Calendar && f.calendar != "" {
		s.Calendar = portal.ParseCalendar(f.calendar)
	}
	if want.Exams {
		s.Exams, _ = portal.ParseExamHistory(f.examHistory)
	}
	if want.HallTicket && d.HallTicket != nil {
		s.HallTicket = []byte("%PDF-1.4\n% mock hall ticket\n")
	}
	courses := map[string]portal.Course{}
	for _, c := range d.Courses {
		courses[c.Code] = c
	}
	for _, code := range want.History {
		if s.History == nil {
			s.History = map[string]*portal.CourseHistory{}
		}
		if c, ok := courses[code]; ok && want.Unchanged(c) {
			continue // unchanged since the browser's copy, like the real client
		}
		h, _ := portal.ParseAttendanceList(f.attendanceList)
		if h != nil {
			h.Code = code
		}
		s.History[code] = h
	}
	return s, nil
}

func main() {
	addr := flag.String("addr", "127.0.0.1:8787", "listen address")
	fx := flag.String("fixture", "", "serve this saved dashboard HTML instead of the real portal")
	flag.Parse()

	client := portal.NewClient()
	client.Logf = log.Printf // per-page status for debugging; never credentials or URLs
	var f api.Fetcher = client
	if *fx == "" {
		log.Printf("real portal, residential proxy: %t (OXYLABS_USERNAME/PASSWORD)", client.Proxied())
	}
	if *fx != "" {
		b, err := os.ReadFile(*fx)
		if err != nil {
			log.Fatal(err)
		}
		// timetable.html and calendar.html next to the dashboard fixture are picked up automatically
		dir := filepath.Dir(*fx)
		tt, _ := os.ReadFile(filepath.Join(dir, "timetable.html"))
		cal, _ := os.ReadFile(filepath.Join(dir, "calendar.html"))
		al, _ := os.ReadFile(filepath.Join(dir, "attendancelist.html"))
		ex, _ := os.ReadFile(filepath.Join(dir, "examhistory.html"))
		f = fixture{dashboard: string(b), timetable: string(tt), calendar: string(cal),
			attendanceList: string(al), examHistory: string(ex)}
		log.Printf("fixture mode: %s (timetable: %t, calendar: %t)", *fx, len(tt) > 0, len(cal) > 0)
	}

	mux := http.NewServeMux()
	mux.Handle("/api/attendance", api.Attendance(f))
	// feedback: sent for real with RESEND_API_KEY/FEEDBACK_FROM/FEEDBACK_TO set, logged otherwise
	var mail api.Mailer = logMailer{}
	if m := api.ResendFromEnv(); m != nil {
		mail = m
	}
	mux.Handle("/api/feedback", api.Feedback(mail))
	// notes: all in memory (no Drive, no database), so the screens can be tried offline.
	// Files vanish when the dev server stops. The store's links are relative, so they go through Vite's /api proxy.
	store := notes.NewMemStore("")
	store.Delay = 2 * time.Second // feel like a real upload
	store.Routes(mux)
	signer, _ := notes.NewSigner("dev-only-secret-dev-only-secret-0")
	devNotes := &api.NotesDeps{
		Svc:     &notes.Service{Repo: notes.NewMemRepo(), Store: store, Notify: api.ReportNotifier(mail, "http://localhost:5180")},
		Signer:  signer,
		Portal:  f,
		Origins: []string{"http://localhost:5180", "http://127.0.0.1:5180", "http://localhost:5181", "http://127.0.0.1:5181"},
	}
	mux.Handle("/api/notes", api.Notes(func() (*api.NotesDeps, error) { return devNotes, nil }))
	log.Printf("listening on http://%s", *addr)
	log.Fatal(http.ListenAndServe(*addr, mux))
}

// logMailer prints feedback instead of emailing it (local runs without Resend).
type logMailer struct{}

func (logMailer) Send(_ context.Context, usn, message string) error {
	log.Printf("feedback (not sent, no RESEND_API_KEY) from %s: %q", usn, message)
	return nil
}
