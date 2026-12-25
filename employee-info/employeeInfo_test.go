package employeeInfo

import (
	"bytes"
	"encoding/json"
	"io"
	"io/ioutil"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/umar-muneer/go-careaxiom-utilities/authentication"
)

const (
	storedAccessToken    = "placeholder-stored-access-token"
	storedRefreshToken   = "placeholder-stored-refresh-token"
	refreshedAccessToken = "placeholder-refreshed-access-token"
)

func TestGetEmployeesWithBirthdaysDoesNotLogGoogleTokens(t *testing.T) {
	cases := []struct {
		name         string
		expiry       time.Time
		bearerToken  string
		expectReload bool
	}{
		{"expired token is refreshed", time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC), refreshedAccessToken, true},
		{"valid token is used as stored", time.Now().Add(time.Hour), storedAccessToken, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			google := useFakeGoogle(t, tc.expiry)

			var code int
			logs := captureStdout(t, func() {
				req := httptest.NewRequest(http.MethodGet, "/birthdays/employees?office=PK&date=01/01/2020", nil)
				rec := httptest.NewRecorder()
				GetEmployeesWithBirthdays(rec, req)
				code = rec.Code
			})

			if code != http.StatusOK {
				t.Fatalf("status = %d, want %d", code, http.StatusOK)
			}
			if google.refreshed != tc.expectReload {
				t.Errorf("token refreshed = %v, want %v", google.refreshed, tc.expectReload)
			}
			if google.sheetsBearer != tc.bearerToken {
				t.Errorf("sheets request bearer = %q, want %q", google.sheetsBearer, tc.bearerToken)
			}
			for _, secret := range []string{storedRefreshToken, storedAccessToken, refreshedAccessToken} {
				if strings.Contains(logs, secret) {
					t.Errorf("stdout contains Google token %q:\n%s", secret, logs)
				}
			}
		})
	}
}

// fakeGoogle serves the stored OAuth token from S3, the Google token endpoint
// and the Sheets API through http.DefaultTransport.
type fakeGoogle struct {
	token        []byte
	refreshed    bool
	sheetsBearer string
}

func useFakeGoogle(t *testing.T, expiry time.Time) *fakeGoogle {
	token, err := json.Marshal(map[string]interface{}{
		"access_token":  storedAccessToken,
		"refresh_token": storedRefreshToken,
		"token_type":    "Bearer",
		"expiry":        expiry,
	})
	if err != nil {
		t.Fatal(err)
	}
	google := &fakeGoogle{token: token}

	previous := http.DefaultTransport
	http.DefaultTransport = google
	t.Cleanup(func() { http.DefaultTransport = previous })

	t.Setenv("AWS_ACCESS_KEY_ID", "placeholder-access-key")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "placeholder-secret-key")
	t.Setenv("AWS_REGION", "us-east-1")
	t.Setenv("AWS_S3_BUCKET", "tokens")
	t.Setenv("AWS_S3_FOLDER", "careaxiom")
	t.Setenv("CREDENTIALS_FILE_NAME", "google.credentials")
	t.Setenv("CLIENT_ID", "placeholder-client-id")
	t.Setenv("CLIENT_SECRET", "placeholder-client-secret")
	t.Setenv("SHEETS_API_URL", "https://sheets.googleapis.com/v4/spreadsheets")
	t.Setenv("BIRTHDAY_ANNIVERSARIES_SPREADSHEET_ID", "birthdays")
	t.Setenv("BIRTHDAY_ANNIVERSARIES_SHEET_NAME", "Sheet1")

	authentication.New(authentication.Parameters{
		OAuthScopes: []string{"https://www.googleapis.com/auth/spreadsheets"},
	})
	return google
}

func (g *fakeGoogle) RoundTrip(req *http.Request) (*http.Response, error) {
	switch host := req.URL.Hostname(); {
	case strings.HasSuffix(host, "amazonaws.com"):
		if !strings.Contains(req.URL.Opaque+req.URL.Path, "careaxiom/google.credentials") {
			return response(http.StatusNotFound, "NoSuchKey"), nil
		}
		return response(http.StatusOK, string(g.token)), nil
	case host == "accounts.google.com":
		body, err := ioutil.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		form, err := url.ParseQuery(string(body))
		if err != nil {
			return nil, err
		}
		if form.Get("refresh_token") != storedRefreshToken {
			return response(http.StatusBadRequest, `{"error":"invalid_grant"}`), nil
		}
		g.refreshed = true
		return response(http.StatusOK, `{"access_token":"`+refreshedAccessToken+`","token_type":"Bearer","expires_in":3600}`), nil
	case host == "sheets.googleapis.com":
		g.sheetsBearer = strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer ")
		return response(http.StatusOK, `{"values":[["Ada","ada@example.com","01/01/1990","01/01/2010","PK"]]}`), nil
	}
	return response(http.StatusBadGateway, "unexpected host "+req.URL.Host), nil
}

func response(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       ioutil.NopCloser(strings.NewReader(body)),
	}
}

func captureStdout(t *testing.T, fn func()) string {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout := os.Stdout
	os.Stdout = w
	var out bytes.Buffer
	done := make(chan struct{})
	go func() {
		io.Copy(&out, r)
		close(done)
	}()
	defer func() {
		os.Stdout = stdout
	}()
	fn()
	w.Close()
	<-done
	return out.String()
}
