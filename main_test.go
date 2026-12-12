package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestRetryAndBalanceConservation(t *testing.T) {
	l := newLedger()
	input := request{"checking", "savings", 250}
	first, replay, err := l.move("testing-key", input)
	if err != nil || replay || first.Entries[0].Delta+first.Entries[1].Delta != 0 {
		t.Fatalf("first: %+v %v %v", first, replay, err)
	}
	again, replay, err := l.move("testing-key", input)
	if err != nil || !replay || again != first {
		t.Fatalf("retry: %+v %v %v", again, replay, err)
	}
	if l.accounts[0].Balance != 750 || l.accounts[1].Balance != 250 || len(l.history) != 1 {
		t.Fatalf("ledger changed: %+v / %v", l.accounts, l.history)
	}
	if _, _, err := l.move("testing-key", request{"checking", "savings", 200}); err != errConflict {
		t.Fatalf("expected conflict: %v", err)
	}
	if len(l.history) != 1 {
		t.Fatal("conflict mutated the ledger")
	}
}

func TestRejectInvalidTransfers(t *testing.T) {
	for _, tc := range []struct {
		name, key string
		request   request
		want      error
	}{
		{"insufficient", "testing-key", request{"savings", "checking", 1}, errFunds},
		{"overflow guard", "testing-key", request{"checking", "savings", 9223372036854775807}, errFunds},
		{"zero", "testing-key", request{"checking", "savings", 0}, errInvalid},
		{"negative", "testing-key", request{"checking", "savings", -1}, errInvalid},
		{"same account", "testing-key", request{"checking", "checking", 1}, errInvalid},
		{"unknown account", "testing-key", request{"other", "checking", 1}, errInvalid},
		{"missing key", "", request{"checking", "savings", 1}, errKey},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := newLedger()
			_, _, err := l.move(tc.key, tc.request)
			if err != tc.want || len(l.history) != 0 || l.accounts[0].Balance != 1000 || l.accounts[1].Balance != 0 || len(l.keys) != 0 {
				t.Fatalf("err = %v, accounts = %+v", err, l.accounts)
			}
		})
	}
}
func TestConcurrentRetryDebitsOnlyOnce(t *testing.T) {
	l := newLedger()
	var wg sync.WaitGroup
	var created atomic.Int32
	for range 48 {
		wg.Go(func() {
			got, replay, err := l.move("parallel-key", request{"checking", "savings", 250})
			if err != nil || got.ID != "SIM-0001" {
				t.Errorf("transfer: %+v; %v", got, err)
			}
			if !replay {
				created.Add(1)
			}
		})
	}
	wg.Wait()
	if created.Load() != 1 || len(l.history) != 1 || l.accounts[0].Balance != 750 || l.accounts[1].Balance != 250 {
		t.Fatalf("created %d, accounts %+v", created.Load(), l.accounts)
	}
}
func TestConcurrencyCannotOverdraw(t *testing.T) {
	l := newLedger()
	var wg sync.WaitGroup
	var approved atomic.Int32
	for i := range 24 {
		wg.Go(func() {
			_, _, e := l.move(fmt.Sprintf("different-key-%d", i), request{"checking", "savings", 200})
			if e == nil {
				approved.Add(1)
			} else if e != errFunds {
				t.Error(e)
			}
		})
	}
	wg.Wait()
	if approved.Load() != 5 || l.accounts[0].Balance != 0 || l.accounts[1].Balance != 1000 {
		t.Fatalf("approved %d, accounts %+v", approved.Load(), l.accounts)
	}
}
func TestSessionCapStillAllowsRetry(t *testing.T) {
	l := newLedger()
	for i := range 200 {
		input := request{"checking", "savings", 1}
		if i%2 == 1 {
			input = request{"savings", "checking", 1}
		}
		if _, _, e := l.move(fmt.Sprintf("capacity-%d", i), input); e != nil {
			t.Fatal(e)
		}
	}
	if _, _, e := l.move("capacity-extra", request{"checking", "savings", 1}); e != errCapacity {
		t.Fatalf("expected limit: %v", e)
	}
	if t0, again, e := l.move("capacity-0", request{"checking", "savings", 1}); e != nil || !again || t0.ID != "SIM-0001" {
		t.Fatalf("retry failed: %+v / %v / %v", t0, again, e)
	}
}
func call(handler http.Handler, method, path, host, origin, contentType, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = host
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("Idempotency-Key", "testing-http")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	return w
}
func TestHTTPWorkflow(t *testing.T) {
	app := app(newLedger())
	home := call(app, "GET", "/", address, "", "", "")
	if home.Code != 200 || !strings.Contains(home.Body.String(), "Digital Banking Platform") || !strings.Contains(home.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Fatalf("app page: %d %s", home.Code, home.Body)
	}
	for _, path := range []string{"/demo.js", "/demo.css"} {
		if w := call(app, "GET", path, address, "", "", ""); w.Code != 200 {
			t.Fatalf("%s: %d", path, w.Code)
		}
	}
	icon := call(app, "GET", "/portal-hellheim.svg", address, "", "", "")
	if !strings.Contains(home.Body.String(), `href="/portal-hellheim.svg"`) ||
		!strings.Contains(home.Header().Get("Content-Security-Policy"), "img-src 'self'") ||
		icon.Code != 200 || icon.Header().Get("Content-Type") != "image/svg+xml" ||
		!strings.Contains(icon.Body.String(), "<svg") {
		t.Fatalf("favicon: %d %s", icon.Code, icon.Header().Get("Content-Type"))
	}
	transferJSON := `{"from":"checking","to":"savings","cents":250}`
	for i, want := range []int{201, 200} {
		w := call(app, "POST", "/api/transfers", address, "http://"+address, "application/json", transferJSON)
		var payload struct {
			Transfer transfer
			Replayed bool
		}
		if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil || w.Code != want || payload.Replayed != (i == 1) || payload.Transfer.ID != "SIM-0001" {
			t.Fatalf("attempt %d: %d %s", i, w.Code, w.Body)
		}
	}
	w := call(app, "GET", "/api/ledger", address, "", "", "")
	var result struct {
		Accounts [2]account
		History  []transfer
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != 200 || len(result.History) != 1 || result.Accounts[0].Balance != 750 || result.Accounts[1].Balance != 250 {
		t.Fatalf("ledger: %d %s", w.Code, w.Body)
	}
}
func TestHTTPRejectsUntrustedOrMalformedRequests(t *testing.T) {
	l := newLedger()
	handler := app(l)
	for _, tc := range []struct {
		name, host, origin, contentType, body string
		status                                int
	}{
		{"foreign origin", address, "https://example.invalid", "application/json", "{}", 403},
		{"foreign host", "example.invalid", "", "application/json", "{}", 400},
		{"wrong media", address, "", "text/plain", "{}", 415},
		{"invalid json", address, "", "application/json", "x", 400},
		{"trailing json", address, "", "application/json", "{} {}", 400},
		{"unknown field", address, "", "application/json", `{"extra":1}`, 400},
		{"fractional cents", address, "", "application/json", `{"cents":1.5}`, 400},
		{"oversized", address, "", "application/json", strings.Repeat(" ", 2048) + "{}", 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := call(handler, "POST", "/api/transfers", tc.host, tc.origin, tc.contentType, tc.body)
			if tc.status != w.Code || len(l.history) != 0 {
				t.Fatalf("expected %d, got %d / %s", tc.status, w.Code, w.Body)
			}
		})
	}
}
