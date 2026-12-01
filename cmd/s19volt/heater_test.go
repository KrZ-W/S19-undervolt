package main

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHeaterLevels(t *testing.T) {
	got := heaterLevels(map[string]levelEntry{
		"1500": {T: 1605, W: 1495}, "500": {T: 610, W: 497}, "2000": {}, "x": {T: 1},
	})
	want := []heaterLevel{{500, 497, 610}, {1500, 1495, 1605}, {2000, 2000, 2000}}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("level %d: got %+v want %+v", i, got[i], want[i])
		}
	}
}

// watts 0 is a pause; 1..299 and > 3000 are refused before anything changes.
func TestLevelRefusesBadWatts(t *testing.T) {
	for _, body := range []string{`{"watts": 100}`, `{"watts": 3500}`, `{"watts": -1}`, `nope`} {
		rec := httptest.NewRecorder()
		handleLevel(rec, httptest.NewRequest("POST", "/api/level", strings.NewReader(body)))
		if rec.Code != 400 {
			t.Fatalf("%s: code %d", body, rec.Code)
		}
	}
}
