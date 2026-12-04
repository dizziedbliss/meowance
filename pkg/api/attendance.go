// Package api is the HTTP layer: POST /api/attendance takes a USN + date of birth,
// fetches that student's dashboard from the portal and returns it as JSON with the
// bunk math already done. Nothing is stored or logged.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dizziedbliss/meowance/pkg/attend"
	"github.com/dizziedbliss/meowance/pkg/portal"
	usnfmt "github.com/dizziedbliss/meowance/pkg/usn"
)

// Fetcher is what the handler needs from the portal (a real *portal.Client, or a fixture in dev).
type Fetcher interface {
	Fetch(ctx context.Context, usn string, dob time.Time, want portal.Extras) (*portal.Snapshot, error)
}

// Request is the JSON body: dob is DDMMYYYY, matching how students type it.
// Extras names the pages wanted besides the dashboard: "timetable", "calendar",
// "exams", "hallticket" (the PDF), and per course "history:<code>" (class by class; "history:all" for
// every course, used at login). "history:<code>@<attended>/<conducted>" says the
// browser has that course's page for those counts: it's skipped if they still hold.
type Request struct {
	USN    string   `json:"usn"`
	DOB    string   `json:"dob"`
	Extras []string `json:"extras"`
}

// Student is who's logged in. Dept is the two-letter branch code inside the USN (CI, CS, VL…).
type Student struct {
	USN         string `json:"usn"`
	Name        string `json:"name"`
	Dept        string `json:"dept"`
	Sem         string `json:"sem"`
	Section     string `json:"section"`
	LastUpdated string `json:"lastUpdated"`
}

// Course carries the raw counts plus the three numbers the UI needs.
type Course struct {
	Code      string  `json:"code"`
	Name      string  `json:"name"`
	Credits   float64 `json:"credits"`
	Attended  int     `json:"attended"`
	Conducted int     `json:"conducted"`
	Percent   float64 `json:"percent"` // one decimal
	Need75    int     `json:"need75"`  // classes in a row to get back to 75 (0 if there)
	Need85    int     `json:"need85"`  // classes in a row to get back to 85 (0 if there)
	Skip85    int     `json:"skip85"`  // classes you can miss and stay at or above 85

	CIE      []portal.CIEPart `json:"cie"`      // internal assessments so far, never null
	CIETotal float64          `json:"cieTotal"` // as the portal totals it
	CIEMax   float64          `json:"cieMax"`   // usually 50
}

type Response struct {
	Student Student  `json:"student"`
	Courses []Course `json:"courses"`
	// Timetable is this week's classes: left out when not asked for, null when
	// the portal's timetable page couldn't be fetched, [] for a week with no classes.
	Timetable json.RawMessage `json:"timetable,omitempty"`
	// Calendar is the semester's calendar of events: left out when not asked
	// for, null when it couldn't be fetched.
	Calendar json.RawMessage `json:"calendar,omitempty"`
	// History is keyed by course code, each null when its page couldn't be
	// fetched; left out when not asked for.
	History map[string]*portal.CourseHistory `json:"history,omitempty"`
	// Exams is every past semester's results: left out when not asked for,
	// null when it couldn't be fetched.
	Exams json.RawMessage `json:"exams,omitempty"`
	// HallTicket is there only while the portal offers one.
	HallTicket *HallTicket `json:"hallTicket,omitempty"`
	// HallTicketFile is the PDF as base64: left out when not asked for, null
	// when there is none or it couldn't be fetched.
	HallTicketFile json.RawMessage `json:"hallTicketFile,omitempty"`
}

// HallTicket says which semester's hall ticket can be downloaded.
type HallTicket struct {
	Sem string `json:"sem"`
}

// Error codes the UI maps to messages.
const (
	CodeBadInput      = "bad_input"
	CodeBadLogin      = "bad_login"
	CodePortalDown    = "portal_down"
	CodePortalChanged = "portal_changed"
	CodeTooManyTries  = "too_many_tries"
	CodePortalBlocked = "portal_blocked"
	CodeOurSide       = "our_side"
	CodeInternal      = "internal"

	// notes sharing
	CodeBadToken       = "bad_token"
	CodeNotFound       = "not_found"
	CodeForbidden      = "forbidden"
	CodeRejected       = "rejected"
	CodeTooManyUploads = "too_many_uploads"
	CodeNotesOff       = "notes_off"
	CodeStorage        = "storage_error"
)

// A course code as the portal prints it (23AI701, 23OEEC71, 23AI704D).
var reCourseCode = regexp.MustCompile(`^[0-9]{2}[A-Z0-9]{2,10}$`)

// Counts a cached history page reflects: attended/conducted.
var reCounts = regexp.MustCompile(`^[0-9]{1,4}/[0-9]{1,4}$`)

// maxCourses caps per-course extras in one request; a semester has ~6 courses.
const maxCourses = 20

func appendOnce(list []string, s string) []string {
	if slices.Contains(list, s) {
		return list
	}
	return append(list, s)
}

// fetchBudget is how long one login may take, all retries included.
var fetchBudget = 50 * time.Second

// Attendance returns the POST /api/attendance handler.
func Attendance(f Fetcher) http.HandlerFunc {
	return attendance(f, newLimiter(time.Now))
}

func attendance(f Fetcher, lim *limiter) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			writeErr(w, http.StatusMethodNotAllowed, CodeBadInput)
			return
		}
		var req Request
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, CodeBadInput)
			return
		}
		usn, dob, want, ok := validate(req, time.Now())
		if !ok {
			writeErr(w, http.StatusBadRequest, CodeBadInput)
			return
		}

		snap, fail := portalLogin(r, f, lim, usn, dob, want)
		if fail != nil {
			fail.write(w)
			return
		}

		writeJSON(w, Build(snap, usn))
	}
}

// loginFail is what to send back when a guarded portal login didn't work out.
type loginFail struct {
	status     int
	code       string
	retryAfter int // seconds, only for too_many_tries
}

func (f *loginFail) write(w http.ResponseWriter) {
	if f.retryAfter > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(f.retryAfter))
	}
	writeErr(w, f.status, f.code)
}

// portalLogin logs a student in to the portal behind the brute-force guard. The attendance
// and notes endpoints both use it (same rules), but they are separate Vercel functions, so each
// warm instance of each keeps its own in-memory counts: a speed bump, not a shared budget.
// The Vercel firewall's per-IP rate limit on both paths is the cross-instance limit.
func portalLogin(r *http.Request, f Fetcher, lim *limiter, usn string, dob time.Time, want portal.Extras) (*portal.Snapshot, *loginFail) {
	// Reserve this attempt before asking the portal. Out of tries for this
	// USN (from this IP, or overall): refuse without contacting the portal.
	ip := clientIP(r)
	p, ok, wait := lim.begin(usn, ip)
	if !ok {
		return nil, &loginFail{http.StatusTooManyRequests, CodeTooManyTries, int(wait.Seconds()) + 1}
	}

	// Finish before Vercel's 60s cap kills us: a cut-off function sends its own
	// 504 page and never releases the reserved try.
	ctx, cancel := context.WithTimeout(r.Context(), fetchBudget)
	snap, err := f.Fetch(ctx, usn, dob, want)
	cancel()
	if errors.Is(err, portal.ErrBadLogin) {
		// a wrong birthday: the reserved attempt stays counted
		return nil, &loginFail{http.StatusUnauthorized, CodeBadLogin, 0}
	}
	lim.done(p, usn, ip, err == nil)
	if err != nil {
		log.Printf("fetch failed: %v", err)
	}
	switch {
	case err == nil:
		return snap, nil
	case errors.Is(err, portal.ErrOurSide):
		return nil, &loginFail{http.StatusBadGateway, CodeOurSide, 0}
	case errors.Is(err, portal.ErrPortalDown):
		return nil, &loginFail{http.StatusBadGateway, CodePortalDown, 0}
	case errors.Is(err, portal.ErrForbidden):
		// the portal is blocking our IP: an upstream failure, not the student's
		return nil, &loginFail{http.StatusBadGateway, CodePortalBlocked, 0}
	case errors.Is(err, portal.ErrPortalChanged):
		return nil, &loginFail{http.StatusBadGateway, CodePortalChanged, 0}
	default:
		return nil, &loginFail{http.StatusInternalServerError, CodeInternal, 0}
	}
}

// validate normalises the USN, parses the DDMMYYYY birthday and reads the extras.
func validate(req Request, now time.Time) (string, time.Time, portal.Extras, bool) {
	var want portal.Extras
	usn := strings.ToUpper(strings.TrimSpace(req.USN))
	if !usnfmt.Valid(usn) {
		return "", time.Time{}, want, false
	}
	dob, err := time.Parse("02012006", strings.TrimSpace(req.DOB))
	if err != nil || dob.Year() < 1970 || dob.After(now) {
		return "", time.Time{}, want, false
	}
	for _, e := range req.Extras {
		kind, code, perCourse := strings.Cut(e, ":")
		code, have, hinted := strings.Cut(code, "@")
		if hinted && (kind != "history" || !reCounts.MatchString(have)) {
			return "", time.Time{}, want, false
		}
		switch {
		case e == "timetable":
			want.Timetable = true
		case e == "calendar":
			want.Calendar = true
		case e == "exams":
			want.Exams = true
		case e == "hallticket":
			want.HallTicket = true
		case e == "history:all":
			want.AllHistory = true
		case perCourse && reCourseCode.MatchString(code) && kind == "history":
			want.History = appendOnce(want.History, code)
			if hinted {
				if want.Have == nil {
					want.Have = map[string]string{}
				}
				want.Have[code] = have
			}
		default:
			return "", time.Time{}, want, false
		}
	}
	if len(want.History) > maxCourses {
		return "", time.Time{}, want, false
	}
	return usn, dob, want, true
}

// Build turns a fetched snapshot into the API response, doing the bunk math.
// usn is the validated login USN (used when the page doesn't show one).
func Build(snap *portal.Snapshot, usn string) Response {
	d := snap.Dashboard
	if d.USN != "" {
		usn = d.USN
	}
	dept := usnfmt.Dept(usn)
	out := Response{
		Student: Student{
			USN: usn, Name: d.Name, Dept: dept, Sem: d.Sem, Section: d.Section, LastUpdated: d.LastUpdated,
		},
	}
	if snap.Asked.Timetable {
		out.Timetable = mustJSON(snap.Timetable) // a nil slice is null: couldn't fetch it
	}
	if snap.Asked.Calendar {
		out.Calendar = mustJSON(snap.Calendar)
	}
	if snap.Asked.Exams {
		out.Exams = mustJSON(snap.Exams)
	}
	if d.HallTicket != nil {
		out.HallTicket = &HallTicket{Sem: d.HallTicket.Sem}
	}
	if snap.Asked.HallTicket {
		out.HallTicketFile = mustJSON(snap.HallTicket) // []byte marshals as base64, nil as null
	}
	if len(snap.Asked.History) > 0 { // skipped (unchanged) courses are simply absent
		out.History = snap.History
		if out.History == nil {
			out.History = map[string]*portal.CourseHistory{}
		}
	}
	for _, c := range d.Courses {
		cie := c.CIE
		if cie == nil {
			cie = []portal.CIEPart{}
		}
		out.Courses = append(out.Courses, Course{
			Code:      c.Code,
			Name:      c.Name,
			Credits:   c.Credits,
			Attended:  c.Attended,
			Conducted: c.Conducted,
			Percent:   math.Round(attend.Ratio(c.Attended, c.Conducted)*1000) / 10,
			Need75:    attend.Recover(c.Attended, c.Conducted, 0.75),
			Need85:    attend.Recover(c.Attended, c.Conducted, 0.85),
			Skip85:    attend.CanBunk(c.Attended, c.Conducted, 0.85),
			CIE:       cie,
			CIETotal:  c.CIETotal,
			CIEMax:    c.CIEMax,
		})
	}
	return out
}

// writeJSON sends v as a 200 JSON reply.
func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": code})
}

// mustJSON encodes parsed portal data, which is plain structs and can't fail.
func mustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}
