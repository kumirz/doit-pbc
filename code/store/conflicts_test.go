package store

import (
	"context"
	"reflect"
	"testing"
	"time"

	"doit-pbc/canonical"
)

// Open conflicts are listed oldest first with what a person needs to
// decide: the key that matched, the record that arrived, and the
// organizations it could be. A conflict no longer OPEN is not listed.
func TestOpenConflictsListsWhatAPersonMustDecide(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	dup := canonical.ExternalRef{System: "sys-a", ObjectType: "Account", ExternalID: "A2"}
	var first, settled string
	if err := s.Tx(ctx, func(tx *Tx) error {
		var err error
		if first, err = tx.OpenConflict("domain", "acme.com", dup, []string{"org_1"}, ft0); err != nil {
			return err
		}
		if _, err = tx.OpenConflict("domain", "globex.com", canonical.ExternalRef{System: "sys-b", ObjectType: "company", ExternalID: "9"},
			[]string{"org_2", "org_3"}, ft0.Add(time.Minute)); err != nil {
			return err
		}
		settled, err = tx.OpenConflict("domain", "initech.com", dup, []string{"org_4"}, ft0.Add(2*time.Minute))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE identity_conflicts SET status = 'RESOLVED' WHERE id = ?`, settled); err != nil {
		t.Fatal(err)
	}

	got, err := s.OpenConflicts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("open conflicts = %+v, want the two still OPEN", got)
	}
	want := Conflict{ID: first, KeyType: "domain", KeyValue: "acme.com", Subject: dup, Candidates: []string{"org_1"}, OpenedAt: ft0}
	if !reflect.DeepEqual(got[0], want) {
		t.Fatalf("first conflict = %+v, want %+v", got[0], want)
	}
	if got[1].KeyValue != "globex.com" || !reflect.DeepEqual(got[1].Candidates, []string{"org_2", "org_3"}) {
		t.Fatalf("second conflict = %+v", got[1])
	}
}

func TestOpenConflictsIsEmptyWithNone(t *testing.T) {
	got, err := openStore(t).OpenConflicts(context.Background())
	if err != nil || len(got) != 0 {
		t.Fatalf("open conflicts = %+v, %v; want none", got, err)
	}
}
