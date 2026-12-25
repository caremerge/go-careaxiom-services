package spreadsheet

import (
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/umar-muneer/go-careaxiom-utilities/authentication"
)

// Stand-in for the OAuth token that authentication.GetClient loads from S3.
const placeholderToken = `{"access_token":"placeholder-access-token","token_type":"Bearer"}`

const filledRow = `{"range":"A15:G15","majorDimension":"ROWS","values":[["Mon","Lunch","Chicken","Rice","Cake","4","2"]]}`

// The Sheets API leaves out rows with no cells, so a blank day has no "values".
const blankRow = `{"range":"A16:G16","majorDimension":"ROWS"}`

func TestHandleReviewBlankRowReleasesReviewLock(t *testing.T) {
	sheets := &fakeSheets{body: filledRow}
	sheetSrv := httptest.NewServer(sheets)
	t.Cleanup(sheetSrv.Close)
	useFakeGoogleServices(t, sheetSrv.URL)

	app := httptest.NewServer(http.HandlerFunc(HandleReview))
	// Only close the listener: Server.Close waits for handlers, which would
	// hang the test instead of failing it if the lock is never released.
	t.Cleanup(func() { app.Listener.Close() })

	filled := postReview(t, app.URL, url.Values{"date": {"15/03/2020"}, "menuType": {"new"}, "score": {"5"}})
	if filled.StatusCode != http.StatusOK {
		t.Fatalf("filled row review status = %d", filled.StatusCode)
	}

	sheets.setBody(blankRow)
	updatesBefore := sheets.updateCount()
	blank := postReview(t, app.URL, url.Values{"date": {"16/03/2020"}, "menuType": {"new"}, "score": {"4"}})
	if blank.StatusCode != http.StatusInternalServerError {
		t.Fatalf("blank row review status = %d, want %d", blank.StatusCode, http.StatusInternalServerError)
	}
	if n := sheets.updateCount() - updatesBefore; n != 0 {
		t.Fatalf("blank row review sent %d sheet update(s)", n)
	}

	// Menu type is validated after the lock is taken, so this only answers
	// if the blank row review released it.
	next := postReview(t, app.URL, url.Values{"date": {"16/03/2020"}, "menuType": {"neither"}, "score": {"1"}})
	if next.StatusCode != http.StatusBadRequest {
		t.Fatalf("next review status = %d, want %d", next.StatusCode, http.StatusBadRequest)
	}
}

func TestHandleReviewPanicReleasesReviewLock(t *testing.T) {
	sheetSrv := httptest.NewServer(&fakeSheets{body: filledRow})
	t.Cleanup(sheetSrv.Close)
	useFakeGoogleServices(t, sheetSrv.URL)

	app := httptest.NewUnstartedServer(http.HandlerFunc(HandleReview))
	app.Config.ErrorLog = log.New(io.Discard, "", 0)
	app.Start()
	t.Cleanup(func() { app.Listener.Close() })

	fakeS3 := http.DefaultClient.Transport
	http.DefaultClient.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == sheetSrv.Listener.Addr().String() {
			panic("sheet read failed")
		}
		return fakeS3.RoundTrip(r)
	})
	client := &http.Client{Timeout: time.Second}
	if resp, err := client.PostForm(app.URL, url.Values{"date": {"15/03/2020"}, "menuType": {"new"}, "score": {"4"}}); err == nil {
		resp.Body.Close()
		t.Fatalf("expected the panicking review to drop the connection, got status %d", resp.StatusCode)
	}
	http.DefaultClient.Transport = fakeS3

	next := postReview(t, app.URL, url.Values{"date": {"15/03/2020"}, "menuType": {"neither"}, "score": {"1"}})
	if next.StatusCode != http.StatusBadRequest {
		t.Fatalf("next review status = %d, want %d", next.StatusCode, http.StatusBadRequest)
	}
}

func postReview(t *testing.T, endpoint string, form url.Values) *http.Response {
	t.Helper()
	client := &http.Client{Timeout: time.Second}
	resp, err := client.PostForm(endpoint, form)
	if err != nil {
		t.Fatalf("POST review: %v", err)
	}
	resp.Body.Close()
	return resp
}

type fakeSheets struct {
	mu      sync.Mutex
	body    string
	updates int
}

func (s *fakeSheets) setBody(body string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.body = body
}

func (s *fakeSheets) updateCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.updates
}

func (s *fakeSheets) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Method == http.MethodPut {
		s.updates++
		return
	}
	w.Header().Set("Content-Type", "application/json")
	io.WriteString(w, s.body)
}

// useFakeGoogleServices points the menus at the fake sheet server and answers
// the S3 token read made through http.DefaultClient with placeholderToken.
func useFakeGoogleServices(t *testing.T, sheetsURL string) {
	t.Helper()
	authentication.New(authentication.Parameters{
		OAuthScopes: []string{"https://www.googleapis.com/auth/spreadsheets"},
		BaseURL:     "/authenticate",
	})
	t.Setenv("AWS_REGION", "us-east-1")
	t.Setenv("AWS_ACCESS_KEY_ID", "placeholder")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "placeholder")
	t.Setenv("AWS_SESSION_TOKEN", "")
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(t.TempDir(), "missing"))
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(t.TempDir(), "missing"))
	t.Setenv("AWS_S3_BUCKET", "bucket")
	t.Setenv("AWS_S3_FOLDER", "folder")
	t.Setenv("CREDENTIALS_FILE_NAME", "credentials")
	t.Setenv("SHEETS_API_URL", sheetsURL)
	t.Setenv("NEW_MENU_SPREADSHEET_ID", "sheet")
	t.Setenv("NEW_MENU_SHEET_OFFSET", "0")
	t.Setenv("NEW_MENU_TITLE", "New")

	sheetsHost := strings.TrimPrefix(sheetsURL, "http://")
	original := http.DefaultClient.Transport
	t.Cleanup(func() { http.DefaultClient.Transport = original })
	http.DefaultClient.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == sheetsHost {
			return http.DefaultTransport.RoundTrip(r)
		}
		return &http.Response{
			StatusCode:    http.StatusOK,
			Header:        make(http.Header),
			Body:          io.NopCloser(wholeBodyWithEOF(placeholderToken)),
			ContentLength: int64(len(placeholderToken)),
			Request:       r,
		}, nil
	})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// filetransfer.S3IO fetches the object again on every Read and reports len(p)
// read unless the body returns an error, so the body has to hand back the
// whole token together with io.EOF.
type wholeBodyWithEOF string

func (b wholeBodyWithEOF) Read(p []byte) (int, error) {
	return copy(p, b), io.EOF
}
