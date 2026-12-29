package store

import (
	"database/sql"
	"errors"
	"testing"
)

// The router may judge a stop with work in the background only after a while.
func TestSilentRun(t *testing.T) {
	s := newStore(t)
	c := activeRun(t, s, newTask(t, s))
	want := func(now int64, silent bool) {
		t.Helper()
		err := s.write(t.Context(), func(tx *sql.Tx) error {
			_, err := silentRun(t.Context(), tx, 1, now)
			return err
		})
		if silent && err != nil || !silent && !errors.Is(err, ErrNotSilent) {
			t.Errorf("silentRun = %v, want silent = %v", err, silent)
		}
	}
	const later = int64(1) << 60
	want(later, false) // it has not worked yet

	startTurn(t, s, c, "typed")
	if err := s.EndTurn(t.Context(), c, "Tests run.", 1); err != nil {
		t.Fatal(err)
	}
	deadline := run(t, s, c.RunID).TurnEndedAt + 10*60*1000
	want(nowMS(), false)
	want(deadline-1, false)
	want(deadline, true)

	startTurn(t, s, c, "typed")
	want(later, false)
	endTurn(t, s, c) // nothing in the background
	want(nowMS(), true)
	addMessageOf(t, s, Message{TaskID: 1, Recipient: ToTask, Author: AuthorSystem, Kind: KindNote, Body: "another task has started", State: MessageQueued})
	want(nowMS(), true)
	addMessageOf(t, s, Message{TaskID: 1, Recipient: ToTask, Author: AuthorSystem, Kind: KindText, Body: "go on", IdleOnly: true, State: MessageQueued})
	want(nowMS(), false)
}
