package store

import (
	"fmt"
	"reflect"
	"testing"
)

func TestLabelColors(t *testing.T) {
	s := newStore(t)
	save := func(labels ...string) Inbox {
		t.Helper()
		item := InboxItem{URL: "u", Kind: InboxPull, Reason: InboxReview, Title: "T", Author: "renovate", Bot: true, Labels: labels, ProjectPath: "/p", UpdatedAt: 1}
		if err := s.SaveInbox(t.Context(), []InboxItem{item}, ""); err != nil {
			t.Fatal(err)
		}
		p, _, err := s.Page(t.Context(), false)
		if err != nil {
			t.Fatal(err)
		}
		if got := p.Inbox.Items[0]; !got.Bot || !reflect.DeepEqual(got.Labels, labels) {
			t.Fatalf("item = %+v, want the labels %q of a bot", got, labels)
		}
		return p.Inbox
	}
	first := save("Bug", "docs").Colors
	if len(first) != 2 || first["bug"] == first["docs"] {
		t.Fatalf("colors = %v, want two different ones", first)
	}
	var many []string
	for i := range LabelColors - 2 {
		many = append(many, fmt.Sprint("label ", i))
	}
	save(many...) // the first two are gone
	all := save("bug", "DOCS").Colors
	if all["bug"] != first["bug"] || all["docs"] != first["docs"] || len(all) != LabelColors {
		t.Errorf("colors = %v, want those of %v again", all, first)
	}
	used := map[int]bool{}
	for _, color := range all {
		used[color] = true
	}
	if len(used) != LabelColors {
		t.Errorf("%d labels have %d colors", len(all), len(used))
	}
}
