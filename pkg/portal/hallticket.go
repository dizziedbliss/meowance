package portal

import (
	"context"
	stdhtml "html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// HallTicket is the dashboard's "Download Sem N Hall Ticket" form. The portal
// only prints it around exams, so most of the time there is none.
type HallTicket struct {
	Sem  string     // "7"
	form url.Values // what the portal's own button posts
}

// maxHallTicket keeps the file, base64 and all, under Vercel's 4.5 MB reply cap.
const maxHallTicket = 3 << 20

var (
	reHallForm    = regexp.MustCompile(`(?s)<form[^>]*name="hallticket([0-9]+)"[^>]*>(.*?)</form>`)
	reHiddenInput = regexp.MustCompile(`<input[^>]*name="([^"]+)"[^>]*value="([^"]*)"`)
)

// parseHallTicket returns the dashboard's hall ticket form, or nil if it has none.
func parseHallTicket(page string) *HallTicket {
	m := reHallForm.FindStringSubmatch(reComment.ReplaceAllString(page, ""))
	if m == nil {
		return nil
	}
	form := url.Values{}
	for _, in := range reHiddenInput.FindAllStringSubmatch(m[2], -1) {
		form.Set(in[1], stdhtml.UnescapeString(in[2]))
	}
	// only ever post the hall ticket report, whatever else the page might hold
	if form.Get("option") != "com_report" || form.Get("id") != "hallticket" {
		return nil
	}
	return &HallTicket{Sem: m[1], form: form}
}

// hallTicketFile presses the dashboard's button in the same session. Best effort:
// nil unless a whole PDF of a sendable size comes back.
func (c *Client) hallTicketFile(ctx context.Context, hc *http.Client, t *HallTicket, referer string) []byte {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL, strings.NewReader(t.form.Encode()))
	if err != nil {
		return nil
	}
	setHeaders(req)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Referer", referer)
	resp, err := hc.Do(req)
	if err != nil {
		c.logf("hall ticket: %s", netKind(err))
		return nil
	}
	kind := resp.Header.Get("Content-Type")
	body, err := readBody(resp)
	if err != nil {
		c.logf("hall ticket: %v", err)
		return nil
	}
	ok := strings.HasPrefix(body, "%PDF-") && len(body) <= maxHallTicket
	c.logf("hall ticket: %d bytes, %q, usable %t", len(body), kind, ok)
	if !ok {
		return nil
	}
	return []byte(body)
}
