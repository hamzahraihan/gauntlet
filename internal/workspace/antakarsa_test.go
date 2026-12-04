package workspace

import "testing"

func TestDecodeCreateAttachedResult(t *testing.T) {
	// Shape from Antakarsa's schema: attach mode leaves pid and timeout null.
	out := []byte(`{
	  "task_id": "t_7be27d1688d8f3892cdddff2",
	  "worktree_path": "/repo/.ak/worktree-alpha-1a2b3c4d",
	  "branch": "ak/alpha-1a2b3c4d",
	  "repo_root": "/repo",
	  "mode": "attach",
	  "status": "attached",
	  "pid": null,
	  "timeout": null,
	  "gitignore_warning": null
	}`)
	c, err := decodeCreate(out, "/repo")
	if err != nil {
		t.Fatalf("decodeCreate: %v", err)
	}
	if c.ID != "t_7be27d1688d8f3892cdddff2" || c.Path != "/repo/.ak/worktree-alpha-1a2b3c4d" ||
		c.Branch != "ak/alpha-1a2b3c4d" || c.Source != "/repo" {
		t.Errorf("Checkout = %+v", c)
	}
}

func TestDecodeCreateRejectsIncompleteResult(t *testing.T) {
	if _, err := decodeCreate([]byte(`{"task_id":"t_1"}`), "/repo"); err == nil {
		t.Fatal("decodeCreate accepted a result with no worktree_path")
	}
	if _, err := decodeCreate([]byte(`not json`), "/repo"); err == nil {
		t.Fatal("decodeCreate accepted non-JSON")
	}
}
