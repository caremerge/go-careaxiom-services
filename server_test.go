package main

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/umar-muneer/go-careaxiom-utilities/filetransfer"
)

const (
	adminUser     = "placeholder-admin"
	adminPassword = "placeholder-admin-password"

	storedAccess  = "placeholder-stored-access"
	storedRefresh = "placeholder-stored-refresh"
	signInAccess  = "placeholder-signin-access"
	signInRefresh = "placeholder-signin-refresh"
	authCode      = "placeholder-authorization-code"

	sheetEmployeeID = "casey@example.com"
)

var serviceURL string

// fakeBackends answers the S3, Google token and Sheets requests that the
// filetransfer, authentication and leaves packages send through
// http.DefaultTransport.
type fakeBackends struct {
	base    http.RoundTripper
	mu      sync.Mutex
	objects map[string][]byte
}

func (f *fakeBackends) RoundTrip(req *http.Request) (*http.Response, error) {
	host := req.URL.Hostname()
	switch {
	case host == "accounts.google.com" && strings.Contains(requestPath(req), "/o/oauth2/token"):
		return f.token(req)
	case strings.Contains(host, "amazonaws.com"):
		return f.s3(req, host+requestPath(req))
	case host == "sheets.googleapis.com":
		return f.sheets(req)
	default:
		return f.base.RoundTrip(req)
	}
}

func requestPath(req *http.Request) string {
	if opaque := req.URL.Opaque; opaque != "" {
		if i := strings.Index(opaque, "://"); i >= 0 {
			opaque = opaque[i+3:]
		}
		if i := strings.Index(opaque, "/"); i >= 0 {
			return opaque[i:]
		}
	}
	if req.URL.Path != "" {
		return req.URL.Path
	}
	return "/"
}

func (f *fakeBackends) token(req *http.Request) (*http.Response, error) {
	body, _ := io.ReadAll(req.Body)
	vals, _ := url.ParseQuery(string(body))
	access, refresh := "", vals.Get("refresh_token")
	switch {
	case vals.Get("grant_type") == "authorization_code":
		access, refresh = signInAccess, signInRefresh
	case refresh == storedRefresh:
		access = storedAccess
	case refresh == signInRefresh:
		access = signInAccess
	default:
		return jsonResponse(http.StatusBadRequest, `{"error":"invalid_grant"}`), nil
	}
	payload, _ := json.Marshal(map[string]interface{}{
		"access_token":  access,
		"token_type":    "Bearer",
		"refresh_token": refresh,
		"expires_in":    3600,
	})
	return jsonResponse(http.StatusOK, string(payload)), nil
}

func (f *fakeBackends) s3(req *http.Request, key string) (*http.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch req.Method {
	case http.MethodPut:
		body, _ := io.ReadAll(req.Body)
		f.objects[key] = body
		return jsonResponse(http.StatusOK, ""), nil
	case http.MethodGet:
		body, ok := f.objects[key]
		if !ok {
			return jsonResponse(http.StatusNotFound, ""), nil
		}
		return jsonResponse(http.StatusOK, string(body)), nil
	default:
		return jsonResponse(http.StatusMethodNotAllowed, ""), nil
	}
}

func (f *fakeBackends) sheets(req *http.Request) (*http.Response, error) {
	if req.Header.Get("Authorization") != "Bearer "+storedAccess {
		return jsonResponse(http.StatusForbidden, `{"error":"insufficientPermissions"}`), nil
	}
	payload, _ := json.Marshal(map[string]interface{}{
		"range":  "Leaves!A1:J1",
		"values": [][]string{{sheetEmployeeID, "Casey", "a", "b", "c", "1", "1", "0", "0", "1"}},
	})
	return jsonResponse(http.StatusOK, string(payload)), nil
}

func jsonResponse(status int, body string) *http.Response {
	resp := &http.Response{
		StatusCode:    status,
		Status:        http.StatusText(status),
		Header:        make(http.Header),
		Body:          io.NopCloser(strings.NewReader(body)),
		ContentLength: int64(len(body)),
	}
	resp.Header.Set("Content-Type", "application/json")
	return resp
}

func TestMain(m *testing.M) {
	workDir, err := os.MkdirTemp("", "careaxiom-services")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(workDir)
	if err := os.Chdir(workDir); err != nil {
		panic(err)
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	port := strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
	listener.Close()
	serviceURL = "http://127.0.0.1:" + port

	for k, v := range map[string]string{
		"PORT":                          port,
		"OAUTH_REDIRECT_URL":            serviceURL + "/authenticate/redirect",
		"CLIENT_ID":                     "placeholder-client-id",
		"CLIENT_SECRET":                 "placeholder-client-secret",
		"AUTH_ADMIN_USERNAME":           adminUser,
		"AUTH_ADMIN_PASSWORD":           adminPassword,
		"AWS_REGION":                    "us-east-1",
		"AWS_ACCESS_KEY_ID":             "placeholder-access-key",
		"AWS_SECRET_ACCESS_KEY":         "placeholder-secret-key",
		"AWS_S3_BUCKET":                 "careaxiom-sheets",
		"AWS_S3_FOLDER":                 "whats-for-lunch",
		"CREDENTIALS_FILE_NAME":         "service-credentials.json",
		"SHEETS_API_URL":                "https://sheets.googleapis.com/v4/spreadsheets",
		"LEAVES_BALANCE_SPREADSHEET_ID": "placeholder-sheet",
		"LEAVES_BALANCE_SHEET_NAME":     "Leaves",
	} {
		os.Setenv(k, v)
	}

	http.DefaultTransport = &fakeBackends{base: http.DefaultTransport, objects: map[string][]byte{}}

	go main()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if resp, err := http.Get(serviceURL + "/authenticate"); err == nil {
			resp.Body.Close()
			break
		}
		if time.Now().After(deadline) {
			panic("server did not start")
		}
		time.Sleep(20 * time.Millisecond)
	}

	os.Exit(m.Run())
}

func TestSignInWithoutAdminCredentialsKeepsStoredToken(t *testing.T) {
	cases := []struct {
		name           string
		user, password string
	}{
		{"no credentials", "", ""},
		{"wrong password", adminUser, "placeholder-wrong-password"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			seedStoredToken(t)
			b := newBrowser(t, tc.user, tc.password)

			if resp := b.get(t, "/authenticate/login"); resp.StatusCode != http.StatusUnauthorized {
				t.Fatalf("login status = %d, want %d", resp.StatusCode, http.StatusUnauthorized)
			}
			if resp := b.callback(t, "placeholder-unissued-state"); resp.StatusCode != http.StatusUnauthorized {
				t.Fatalf("callback status = %d, want %d", resp.StatusCode, http.StatusUnauthorized)
			}

			assertStoredToken(t, storedRefresh)
			assertLeaveLookupWorks(t)
		})
	}
}

func TestSignInStateIsBoundToTheAdminBrowser(t *testing.T) {
	t.Run("state replayed without the login cookie", func(t *testing.T) {
		seedStoredToken(t)
		state := newBrowser(t, adminUser, adminPassword).login(t)

		b := newBrowser(t, adminUser, adminPassword)
		if resp := b.callback(t, state); resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("callback status = %d, want %d", resp.StatusCode, http.StatusBadRequest)
		}
		assertStoredToken(t, storedRefresh)
	})

	t.Run("state replayed with a forged login cookie", func(t *testing.T) {
		seedStoredToken(t)
		state := newBrowser(t, adminUser, adminPassword).login(t)

		b := newBrowser(t, adminUser, adminPassword)
		u, _ := url.Parse(serviceURL + "/authenticate")
		b.Jar.SetCookies(u, []*http.Cookie{{Name: "oauth_login", Value: state, Path: "/authenticate"}})
		if resp := b.callback(t, state); resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("callback status = %d, want %d", resp.StatusCode, http.StatusBadRequest)
		}
		assertStoredToken(t, storedRefresh)
	})

	t.Run("login cookie used with another state", func(t *testing.T) {
		seedStoredToken(t)
		b := newBrowser(t, adminUser, adminPassword)
		b.login(t)
		if resp := b.callback(t, "placeholder-unissued-state"); resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("callback status = %d, want %d", resp.StatusCode, http.StatusBadRequest)
		}
		assertStoredToken(t, storedRefresh)
	})
}

func TestAdminSignInReplacesStoredTokenOnce(t *testing.T) {
	seedStoredToken(t)
	b := newBrowser(t, adminUser, adminPassword)
	state := b.login(t)

	if resp := b.callback(t, state); resp.StatusCode != http.StatusOK {
		t.Fatalf("callback status = %d, want %d", resp.StatusCode, http.StatusOK)
	}
	assertStoredToken(t, signInRefresh)
	if _, err := os.Stat("lunch.credentials"); !os.IsNotExist(err) {
		t.Fatalf("callback created a local credentials file: %v", err)
	}

	seedStoredToken(t)
	if resp := b.callback(t, state); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("reused callback status = %d, want %d", resp.StatusCode, http.StatusBadRequest)
	}
	assertStoredToken(t, storedRefresh)
}

type browser struct {
	*http.Client
	user, password string
}

func newBrowser(t *testing.T, user, password string) *browser {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &browser{
		Client: &http.Client{
			Jar: jar,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		user:     user,
		password: password,
	}
}

func (b *browser) get(t *testing.T, path string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, serviceURL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if b.user != "" || b.password != "" {
		req.SetBasicAuth(b.user, b.password)
	}
	resp, err := b.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	return resp
}

func (b *browser) login(t *testing.T) string {
	t.Helper()
	resp := b.get(t, "/authenticate/login")
	if resp.StatusCode != http.StatusTemporaryRedirect {
		t.Fatalf("login status = %d, want %d", resp.StatusCode, http.StatusTemporaryRedirect)
	}
	loc, err := resp.Location()
	if err != nil || loc.Query().Get("state") == "" {
		t.Fatal("login redirect did not carry an oauth state")
	}
	return loc.Query().Get("state")
}

func (b *browser) callback(t *testing.T, state string) *http.Response {
	t.Helper()
	return b.get(t, "/authenticate/redirect?state="+url.QueryEscape(state)+"&code="+url.QueryEscape(authCode))
}

func credentialObject() filetransfer.S3IO {
	return filetransfer.S3IO{
		Bucket: os.Getenv("AWS_S3_BUCKET"),
		Key:    os.Getenv("AWS_S3_FOLDER") + "/" + os.Getenv("CREDENTIALS_FILE_NAME"),
	}
}

func seedStoredToken(t *testing.T) {
	t.Helper()
	payload, _ := json.Marshal(map[string]string{
		"access_token":  storedAccess,
		"token_type":    "Bearer",
		"refresh_token": storedRefresh,
	})
	if _, err := credentialObject().Write(append(payload, '\n')); err != nil {
		t.Fatalf("seed stored token: %v", err)
	}
	assertStoredToken(t, storedRefresh)
}

func assertStoredToken(t *testing.T, wantRefresh string) {
	t.Helper()
	var stored struct {
		RefreshToken string `json:"refresh_token"`
	}
	if err := json.NewDecoder(credentialObject()).Decode(&stored); err != nil {
		t.Fatalf("read stored token: %v", err)
	}
	if stored.RefreshToken != wantRefresh {
		t.Fatalf("stored refresh token = %q, want %q", stored.RefreshToken, wantRefresh)
	}
}

func assertLeaveLookupWorks(t *testing.T) {
	t.Helper()
	resp, err := http.Get(serviceURL + "/leaves/status?employeeID=" + url.QueryEscape(sheetEmployeeID))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), sheetEmployeeID) {
		t.Fatalf("leave lookup status = %d", resp.StatusCode)
	}
}
