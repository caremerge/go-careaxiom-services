package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/umar-muneer/go-careaxiom-utilities/authentication"
)

const (
	leaveSheetID      = "leaves-sheet"
	directorySheetID  = "directory-sheet"
	employeeEmail     = "ada@example.com"
	employeeName      = "Ada Lovelace"
	usEmployeeEmail   = "grace@example.com"
	usEmployeeName    = "Grace Hopper"
	hrEmail           = "hr@example.com"
	birthdayDate      = "25/12/2024"
	pkAnniversaryDate = "01/06/2024"
	usAnniversaryDate = "01/01/2024"
	menuDate          = "25/12/2024"
	menuDish          = "lamb-biryani"

	employeeToken   = "placeholder-employee-token"
	usEmployeeToken = "placeholder-us-employee-token"
	hrToken         = "placeholder-hr-token"
)

type sheetWrite struct {
	method string
	path   string
	body   string
}

// fakeSheets serves the Google Sheets values API used by the handlers and records writes.
type fakeSheets struct {
	mu     sync.Mutex
	writes []sheetWrite
}

func (s *fakeSheets) recordedWrites() []sheetWrite {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]sheetWrite(nil), s.writes...)
}

func (s *fakeSheets) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodGet {
		payload, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.writes = append(s.writes, sheetWrite{method: r.Method, path: r.URL.RequestURI(), body: string(payload)})
		s.mu.Unlock()
		_, _ = w.Write([]byte(`{}`))
		return
	}
	var values [][]string
	switch {
	case strings.Contains(r.URL.Path, leaveSheetID):
		values = [][]string{{employeeEmail, employeeName, "", "", "", "12", "1", "4", "0", "8"}}
	case strings.Contains(r.URL.Path, directorySheetID):
		values = [][]string{
			{employeeName, employeeEmail, "25/12/1990", "01/06/2015", "PK"},
			{usEmployeeName, usEmployeeEmail, "09/12/1906", "01/01/2010", "US"},
		}
	default:
		values = [][]string{{"", "", menuDish, "dal", "kheer", "4", "2"}}
	}
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"range": r.URL.Path, "values": values})
}

// eofBody returns the final bytes together with io.EOF, as net/http response bodies do;
// the S3 GetObject decoder used by authentication.GetClient relies on that.
type eofBody struct {
	data []byte
	off  int
}

func (b *eofBody) Read(p []byte) (int, error) {
	if b.off >= len(b.data) {
		return 0, io.EOF
	}
	n := copy(p, b.data[b.off:])
	b.off += n
	if b.off >= len(b.data) {
		return n, io.EOF
	}
	return n, nil
}

func (b *eofBody) Close() error { return nil }

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// stubStoredOAuthToken answers the S3 read of the stored Sheets OAuth token and passes other traffic through.
func stubStoredOAuthToken(t *testing.T) {
	t.Helper()
	previous := http.DefaultTransport
	direct := &http.Transport{}
	http.DefaultTransport = roundTripper(func(r *http.Request) (*http.Response, error) {
		if !strings.Contains(r.URL.Host, "amazonaws.com") {
			return direct.RoundTrip(r)
		}
		token, _ := json.Marshal(map[string]string{
			"access_token":  "placeholder-access-token",
			"token_type":    "Bearer",
			"refresh_token": "placeholder-refresh-token",
		})
		return &http.Response{
			StatusCode:    http.StatusOK,
			Status:        "200 OK",
			Proto:         "HTTP/1.1",
			ProtoMajor:    1,
			ProtoMinor:    1,
			Header:        make(http.Header),
			Body:          &eofBody{data: token},
			ContentLength: int64(len(token)),
			Request:       r,
		}, nil
	})
	t.Cleanup(func() { http.DefaultTransport = previous })
}

func callerEntry(email, role, token string) string {
	sum := sha256.Sum256([]byte(token))
	return email + ":" + role + ":" + hex.EncodeToString(sum[:])
}

func setServiceEnv(t *testing.T, sheetsURL string) {
	t.Helper()
	env := map[string]string{
		"SHEETS_API_URL":                        sheetsURL,
		"LEAVES_BALANCE_SPREADSHEET_ID":         leaveSheetID,
		"LEAVES_BALANCE_SHEET_NAME":             "Leaves",
		"BIRTHDAY_ANNIVERSARIES_SPREADSHEET_ID": directorySheetID,
		"BIRTHDAY_ANNIVERSARIES_SHEET_NAME":     "Directory",
		"OLD_MENU_SPREADSHEET_ID":               "old-menu-sheet",
		"OLD_MENU_SHEET_OFFSET":                 "0",
		"OLD_MENU_TITLE":                        "old",
		"NEW_MENU_SPREADSHEET_ID":               "new-menu-sheet",
		"NEW_MENU_SHEET_OFFSET":                 "0",
		"NEW_MENU_TITLE":                        "new",
		"AWS_REGION":                            "us-east-1",
		"AWS_ACCESS_KEY_ID":                     "placeholder-access-key",
		"AWS_SECRET_ACCESS_KEY":                 "placeholder-secret-key",
		"AWS_S3_BUCKET":                         "placeholder-bucket",
		"AWS_S3_FOLDER":                         "whats-for-lunch",
		"CREDENTIALS_FILE_NAME":                 "lunch.credentials",
		"CLIENT_ID":                             "placeholder-client-id",
		"CLIENT_SECRET":                         "placeholder-client-secret",
		"OAUTH_REDIRECT_URL":                    "http://127.0.0.1/authenticate/redirect",
		"API_CALLERS": strings.Join([]string{
			callerEntry(employeeEmail, "employee", employeeToken),
			callerEntry(usEmployeeEmail, "employee", usEmployeeToken),
			callerEntry(hrEmail, "hr", hrToken),
		}, ","),
	}
	for key, value := range env {
		t.Setenv(key, value)
	}
}

func newTestServer(t *testing.T) (*httptest.Server, *fakeSheets) {
	t.Helper()
	sheets := &fakeSheets{}
	sheetServer := httptest.NewServer(sheets)
	t.Cleanup(sheetServer.Close)
	setServiceEnv(t, sheetServer.URL)
	stubStoredOAuthToken(t)
	authentication.New(authentication.Parameters{
		OAuthScopes: []string{"https://www.googleapis.com/auth/spreadsheets"},
		BaseURL:     "/authenticate",
	})
	api := httptest.NewServer(newRouter())
	t.Cleanup(api.Close)
	return api, sheets
}

func call(t *testing.T, method, rawURL, token string, form url.Values) (int, string) {
	t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequest(method, rawURL, body)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	defer res.Body.Close()
	payload, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return res.StatusCode, string(payload)
}

func assertRefused(t *testing.T, status int, body string, wantStatus int, hidden ...string) {
	t.Helper()
	if status != wantStatus {
		t.Fatalf("status = %d, want %d; body %s", status, wantStatus, body)
	}
	for _, value := range hidden {
		if strings.Contains(body, value) {
			t.Fatalf("refused response contains %q: %s", value, body)
		}
	}
}

func TestDataRoutesRequireCaller(t *testing.T) {
	api, sheets := newTestServer(t)
	routes := []struct {
		name   string
		path   string
		hidden []string
	}{
		{"leave status", "/leaves/status?employeeID=" + url.QueryEscape(employeeEmail), []string{employeeName, "Balance"}},
		{"birthdays", "/birthdays/employees?office=PK&date=" + url.QueryEscape(birthdayDate), []string{employeeEmail, employeeName}},
		{"PK anniversaries", "/anniversaries/employees?office=PK&date=" + url.QueryEscape(pkAnniversaryDate), []string{employeeEmail, employeeName}},
		{"US anniversaries", "/anniversaries/employees?office=US&date=" + url.QueryEscape(usAnniversaryDate), []string{usEmployeeEmail, usEmployeeName}},
		{"lunch menu", "/whats-for-lunch?date=" + url.QueryEscape(menuDate), []string{menuDish}},
		{"lunch score", "/lunch/review?menuType=new&date=" + url.QueryEscape(menuDate), nil},
	}
	for _, route := range routes {
		t.Run(route.name, func(t *testing.T) {
			for _, token := range []string{"", "unknown-token"} {
				status, body := call(t, http.MethodGet, api.URL+route.path, token, nil)
				assertRefused(t, status, body, http.StatusUnauthorized, route.hidden...)
			}
		})
	}
	if writes := sheets.recordedWrites(); len(writes) != 0 {
		t.Fatalf("refused requests wrote to the spreadsheet: %+v", writes)
	}
}

func TestLunchReviewRequiresCaller(t *testing.T) {
	api, sheets := newTestServer(t)
	form := url.Values{"date": {menuDate}, "menuType": {"new"}, "score": {"1"}}

	status, body := call(t, http.MethodPost, api.URL+"/lunch/review", "", form)
	assertRefused(t, status, body, http.StatusUnauthorized)
	if writes := sheets.recordedWrites(); len(writes) != 0 {
		t.Fatalf("refused review wrote to the spreadsheet: %+v", writes)
	}

	status, body = call(t, http.MethodPost, api.URL+"/lunch/review", employeeToken, form)
	if status != http.StatusOK {
		t.Fatalf("authenticated review: status %d body %s", status, body)
	}
	if writes := sheets.recordedWrites(); len(writes) != 1 || writes[0].method != http.MethodPut {
		t.Fatalf("authenticated review writes = %+v, want one PUT", writes)
	}
}

func TestLeaveStatusLimitedToOwnBalanceOutsideHR(t *testing.T) {
	api, _ := newTestServer(t)
	adaStatus := api.URL + "/leaves/status?employeeID=" + url.QueryEscape(employeeEmail)

	status, body := call(t, http.MethodGet, adaStatus, usEmployeeToken, nil)
	assertRefused(t, status, body, http.StatusForbidden, employeeName, "Balance")

	for name, token := range map[string]string{"own balance": employeeToken, "HR": hrToken} {
		status, body = call(t, http.MethodGet, adaStatus, token, nil)
		if status != http.StatusOK || !strings.Contains(body, `"Balance":8`) {
			t.Fatalf("%s: status %d body %s", name, status, body)
		}
	}

	status, body = call(t, http.MethodGet, api.URL+"/leaves/status", employeeToken, nil)
	if status != http.StatusOK || !strings.Contains(body, employeeName) {
		t.Fatalf("default to caller's own balance: status %d body %s", status, body)
	}
}

func TestDirectoryRoutesServeAuthenticatedCaller(t *testing.T) {
	api, _ := newTestServer(t)
	status, body := call(t, http.MethodGet, api.URL+"/birthdays/employees?office=PK&date="+url.QueryEscape(birthdayDate), employeeToken, nil)
	if status != http.StatusOK || !strings.Contains(body, employeeEmail) {
		t.Fatalf("birthdays: status %d body %s", status, body)
	}
	status, body = call(t, http.MethodGet, api.URL+"/whats-for-lunch?date="+url.QueryEscape(menuDate), employeeToken, nil)
	if status != http.StatusOK || !strings.Contains(body, menuDish) {
		t.Fatalf("lunch menu: status %d body %s", status, body)
	}
}
