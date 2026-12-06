package workapi

import (
	"errors"
	"strings"
	"testing"

	"github.com/steveyegge/beads/issueops"
)

// TestBuildListFilterNoChildren pins how ListRequest.NoChildren reaches the
// filter: alone, beside NoParent (the standalone-issues query) and beside
// ParentID (a parent's childless children). Unlike ParentID with NoParent, the
// last two pairs are lawful.
func TestBuildListFilterNoChildren(t *testing.T) {
	var cfg ListConfig

	filter, err := BuildListFilter(issueops.ListRequest{}, cfg)
	if err != nil {
		t.Fatalf("BuildListFilter: %v", err)
	}
	if filter.NoChildren {
		t.Error("NoChildren is set on a request that did not ask for it")
	}

	filter, err = BuildListFilter(issueops.ListRequest{NoChildren: true}, cfg)
	if err != nil {
		t.Fatalf("BuildListFilter: %v", err)
	}
	if !filter.NoChildren || filter.NoParent || filter.ParentID != nil {
		t.Errorf("NoChildren alone: NoChildren=%v NoParent=%v ParentID=%v", filter.NoChildren, filter.NoParent, filter.ParentID)
	}

	filter, err = BuildListFilter(issueops.ListRequest{NoChildren: true, NoParent: true}, cfg)
	if err != nil {
		t.Fatalf("BuildListFilter with NoParent: %v", err)
	}
	if !filter.NoChildren || !filter.NoParent {
		t.Errorf("NoChildren with NoParent: NoChildren=%v NoParent=%v, want both", filter.NoChildren, filter.NoParent)
	}

	filter, err = BuildListFilter(issueops.ListRequest{NoChildren: true, ParentID: "bd-x"}, cfg)
	if err != nil {
		t.Fatalf("BuildListFilter with ParentID: %v", err)
	}
	if !filter.NoChildren || filter.ParentID == nil || *filter.ParentID != "bd-x" {
		t.Errorf("NoChildren with ParentID: NoChildren=%v ParentID=%v", filter.NoChildren, filter.ParentID)
	}
}

// TestBuildListFilterNoChildrenRefusesReadyFlag pins that the ready query,
// which cannot carry the predicate, refuses it by name instead of answering
// with the parents the caller asked to leave out.
func TestBuildListFilterNoChildrenRefusesReadyFlag(t *testing.T) {
	_, err := BuildListFilter(issueops.ListRequest{ReadyFlag: true, NoChildren: true}, ListConfig{})
	if !errors.Is(err, issueops.ErrValidation) {
		t.Fatalf("BuildListFilter(ReadyFlag, NoChildren) = %v, want an error wrapping ErrValidation", err)
	}
	if !strings.Contains(err.Error(), "--no-children") {
		t.Errorf("error %q does not name --no-children", err)
	}
}
