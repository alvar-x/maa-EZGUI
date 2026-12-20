package store

import (
	"database/sql"
	"errors"
	"reflect"
	"testing"

	"github.com/maa-ezgui/maa-ezgui/internal/domain"
)

func testStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.CreateSingleTask(t.Context(), domain.SingleTask{ID: "task", Mode: domain.TaskModeSource, SourcePath: "task.toml"}); err != nil {
		t.Fatal(err)
	}
	return st
}

func TestAdvanceSequenceRejectsStaleRevision(t *testing.T) {
	st := testStore(t)
	ctx := t.Context()
	stale, err := st.GetActiveSequence(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// An editor commits between the tick's snapshot and its attempted write.
	if _, err := st.SaveActiveSequence(ctx, domain.ActiveSequence{Blocks: []domain.SequenceBlock{
		{ID: "new", RefID: "task", Kind: domain.SeqBlockSingle},
	}}, stale.Revision); err != nil {
		t.Fatal(err)
	}
	want, err := st.GetActiveSequence(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, changed := range []bool{true, false} {
		err := st.WithTx(ctx, func(tx *sql.Tx) error {
			return AdvanceSequence(ctx, tx, stale, want.LastExpandedAt+100, changed)
		})
		if !errors.Is(err, ErrConflict) {
			t.Fatalf("changed=%t stale tick: %v", changed, err)
		}
		got, err := st.GetActiveSequence(ctx)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("stale tick changed editor state: %+v %v", got, err)
		}
	}
}

func TestWithTxPanicRollsBack(t *testing.T) {
	st := testStore(t)
	ctx := t.Context()
	func() {
		defer func() {
			if recover() != "forced panic" {
				t.Fatal("callback panic not propagated")
			}
		}()
		_ = st.WithTx(ctx, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, "UPDATE active_sequence SET revision=99"); err != nil {
				t.Fatal(err)
			}
			panic("forced panic")
		})
	}()
	got, err := st.GetActiveSequence(ctx)
	if err != nil || got.Revision != 1 {
		t.Fatalf("panic left transaction open or committed: %+v %v", got, err)
	}
}

func TestConcurrentAdvanceSequenceHasOneWinner(t *testing.T) {
	st := testStore(t)
	ctx := t.Context()
	seq, err := st.GetActiveSequence(ctx)
	if err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	type outcome struct {
		id  string
		err error
	}
	results := make(chan outcome, 2)
	for _, id := range []string{"first", "second"} {
		go func() {
			next := seq
			next.Blocks = []domain.SequenceBlock{{ID: id, Kind: domain.SeqBlockSingle, RefID: "task", Status: "active", RepeatMode: domain.RepeatOnce}}
			<-start
			err := st.WithTx(ctx, func(tx *sql.Tx) error {
				return AdvanceSequence(ctx, tx, next, seq.LastExpandedAt+1, true)
			})
			results <- outcome{id, err}
		}()
	}
	close(start)
	a, b := <-results, <-results
	if a.err != nil {
		a, b = b, a
	}
	if a.err != nil || !errors.Is(b.err, ErrConflict) {
		t.Fatalf("expected one winner, got %v and %v", a.err, b.err)
	}
	got, err := st.GetActiveSequence(ctx)
	if err != nil || got.Revision != seq.Revision+1 || len(got.Blocks) != 1 || got.Blocks[0].ID != a.id {
		t.Fatalf("unexpected winning state: %+v %v", got, err)
	}
}
