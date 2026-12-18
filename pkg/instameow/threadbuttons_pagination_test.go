package instameow

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestThreadButtonFetchReadsOnePage(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodGet {
			t.Errorf("method = %s, want GET", r.Method)
		}
		if r.URL.RawQuery != "" {
			t.Errorf("first page must not send a cursor, got %q", r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"status":"ok","thread":{"has_older":true,"oldest_cursor":"page-2","items":[{"item_id":"new","item_type":"generic_xma"}]}}`)
	}))
	defer srv.Close()

	items, err := newPostbackTestClient().fetchThreadButtonItems(context.Background(), srv.URL, "thread")
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || len(items) != 1 || items[0].ItemID != "new" {
		t.Fatalf("got %d calls and items %+v", calls, items)
	}
}
