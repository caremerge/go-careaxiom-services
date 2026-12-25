package menu

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

const filledRow = `{"range":"A15:G15","majorDimension":"ROWS","values":[["Mon","Lunch","Chicken","Rice","Cake","4","2"]]}`

// The Sheets API leaves out rows with no cells, so a blank day comes back
// either without "values" or with an empty list.
var blankRows = map[string]string{
	"values omitted": `{"range":"A15:G15","majorDimension":"ROWS"}`,
	"values empty":   `{"range":"A15:G15","majorDimension":"ROWS","values":[]}`,
}

func newTestMenu(t *testing.T, body string, updates *int32) *SpreadSheetMenu {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			atomic.AddInt32(updates, 1)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("SHEETS_API_URL", srv.URL)
	t.Setenv("NEW_MENU_SPREADSHEET_ID", "sheet")
	t.Setenv("NEW_MENU_SHEET_OFFSET", "0")
	t.Setenv("NEW_MENU_TITLE", "New")
	return New(NEWMENUTYPE, srv.Client())
}

func TestGetMenuEntryBlankRowReturnsError(t *testing.T) {
	for name, body := range blankRows {
		t.Run(name, func(t *testing.T) {
			var updates int32
			entry, err := newTestMenu(t, body, &updates).GetMenuEntry("15/03/2020")
			if err == nil {
				t.Fatalf("expected an error for a blank row, got entry %+v", entry)
			}
		})
	}
}

func TestPostReviewBlankRowReturnsErrorWithoutUpdating(t *testing.T) {
	for name, body := range blankRows {
		t.Run(name, func(t *testing.T) {
			var updates int32
			score, err := newTestMenu(t, body, &updates).PostReview("15/03/2020", 4)
			if err == nil {
				t.Fatalf("expected an error for a blank row, got score %v", score)
			}
			if n := atomic.LoadInt32(&updates); n != 0 {
				t.Fatalf("blank row review sent %d sheet update(s)", n)
			}
		})
	}
}

func TestPostReviewFilledRowUpdatesScore(t *testing.T) {
	var updates int32
	score, err := newTestMenu(t, filledRow, &updates).PostReview("15/03/2020", 5)
	if err != nil {
		t.Fatalf("PostReview: %v", err)
	}
	if want := (4.0*2 + 5) / 3; score != want {
		t.Fatalf("score = %v, want %v", score, want)
	}
	if n := atomic.LoadInt32(&updates); n != 1 {
		t.Fatalf("sent %d sheet update(s), want 1", n)
	}
}
