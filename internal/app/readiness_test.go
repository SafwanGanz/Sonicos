package app

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"testing"

	_ "github.com/mattn/go-sqlite3"
)

func TestReadinessDependsOnDatabaseWithoutPairing(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a := App{db: db}
	handler := a.newServer(http.NotFoundHandler()).Handler
	check := func(path string, want int) {
		t.Helper()
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != want {
			t.Fatalf("%s: got %d, want %d", path, rec.Code, want)
		}
	}
	check("/ready", 200)
	check("/other", 404)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	check("/ready", 503)
}
