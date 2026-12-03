package portal

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
)

func TestParseHallTicket(t *testing.T) {
	b, err := os.ReadFile("testdata/dashboard.html")
	if err != nil {
		t.Fatal(err)
	}
	h := parseHallTicket(string(b))
	if h == nil || h.Sem != "6" {
		t.Fatalf("hall ticket = %+v, want sem 6", h)
	}
	for _, k := range []string{"option", "task", "id", "examId", "semId", "secdeptId", "usn"} {
		if h.form.Get(k) == "" {
			t.Errorf("form field %q missing", k)
		}
	}
	for name, page := range map[string]string{
		"no form":       "<html></html>",
		"commented out": "<!--" + regexp.MustCompile(`(?s)<form[^>]*name="hallticket.*?</form>`).FindString(string(b)) + "-->",
		"other report":  `<form name="hallticket6"><input name="option" value="com_user"><input name="id" value="hallticket"></form>`,
	} {
		if got := parseHallTicket(page); got != nil {
			t.Errorf("%s: got %+v, want nil", name, got)
		}
	}
}

func TestHallTicketFileOnlyTakesPDF(t *testing.T) {
	reply := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if body, _ := io.ReadAll(r.Body); r.Method != http.MethodPost || !strings.Contains(string(body), "id=hallticket") {
			t.Errorf("unexpected request: %s %q", r.Method, body)
		}
		io.WriteString(w, reply)
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL}
	ticket := &HallTicket{Sem: "6", form: map[string][]string{"id": {"hallticket"}}}
	for _, tc := range []struct {
		reply string
		ok    bool
	}{
		{"%PDF-1.4 mock", true},
		{"<html>login</html>", false},
		{"%PDF-" + strings.Repeat("x", maxHallTicket), false},
	} {
		reply = tc.reply
		if got := c.hallTicketFile(context.Background(), srv.Client(), ticket, srv.URL); (got != nil) != tc.ok {
			t.Errorf("%d byte reply: usable = %t, want %t", len(tc.reply), got != nil, tc.ok)
		}
	}
}
