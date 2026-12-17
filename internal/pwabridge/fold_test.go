package pwabridge

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

// The cases in testdata/fold.json are shared with the app, which folds the
// same events into the same picture. A change here is a change there.
func TestFoldCases(t *testing.T) {
	raw, err := os.ReadFile("testdata/fold.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name   string
		Start  Snapshot
		Events []Event
		Want   Snapshot
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			st := newState(c.Start)
			var seq uint64
			for _, ev := range c.Events {
				st.fold(ev)
				seq = ev.Seq
			}
			got, _ := json.Marshal(st.copy(seq))
			want, _ := json.Marshal(c.Want)
			var g, w any
			_ = json.Unmarshal(got, &g)
			_ = json.Unmarshal(want, &w)
			if !reflect.DeepEqual(g, w) {
				t.Fatalf("got  %s\nwant %s", got, want)
			}
		})
	}
}

func TestHistoryKeepsTheNewestRows(t *testing.T) {
	st := newState(Snapshot{})
	for range historyRoom + 3 {
		st.fold(Event{Kind: KindNotice, Text: "n"})
	}
	st.fold(Event{Kind: KindText, Text: "a"})
	st.fold(Event{Kind: KindText, Text: "b"})
	snap := st.copy(0)
	if len(snap.History) != historyRoom || !snap.Truncated {
		t.Fatalf("rows=%d truncated=%v", len(snap.History), snap.Truncated)
	}
	if last := snap.History[len(snap.History)-1]; last.Text != "ab" {
		t.Fatalf("streaming row after a trim: %+v", last)
	}
}

func TestClipKeepsTheTailOnARuneBoundary(t *testing.T) {
	got := clip(strings.Repeat("é", outputRoom) + "end")
	if len(got) > outputRoom || !utf8.ValidString(got) || !strings.HasSuffix(got, "end") {
		t.Fatalf("clip kept %d bytes, valid=%v", len(got), utf8.ValidString(got))
	}
}
