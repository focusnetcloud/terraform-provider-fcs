package client

import "testing"

func TestFindInListToleratesBrokenForeignEntry(t *testing.T) {
	entry, found, incomplete, warnings, err := FindInList([]byte(`[{"id":"a","x":1},{"id":7},{"id":"b"}]`), "id", "b")
	if err != nil || !found || !incomplete || string(entry) != `{"id":"b"}` || len(warnings) != 1 || warnings[0].Code != "foreign_entry_unreadable" || warnings[0].ObjectID != "7" {
		t.Fatalf("entry=%s found=%v incomplete=%v warnings=%+v err=%v", entry, found, incomplete, warnings, err)
	}
}

func TestFindInListNotFoundButIncomplete(t *testing.T) {
	_, found, incomplete, warnings, err := FindInList([]byte(`[{"id":"a"},{"id":7}]`), "id", "c")
	if err != nil || found || !incomplete || len(warnings) != 1 {
		t.Fatalf("found=%v incomplete=%v warnings=%+v err=%v", found, incomplete, warnings, err)
	}
}

func TestFindIdenticalSkipsSystemEntries(t *testing.T) {
	raw := []byte(`[{"id":"system","x":1,"is_system":true},{"id":"default","x":1,"is_system_default":true},{"id":"managed","x":1,"managed_by":"service"},{"id":"invalid","x":"bad"},{"id":"different","x":2},{"id":"same","x":1,"extra":true}]`)
	id, found, warnings, err := FindIdentical(raw, "id", map[string]any{"x": 1})
	if err != nil || !found || id != "same" || len(warnings) != 1 || warnings[0].ObjectID != "invalid" {
		t.Fatalf("id=%q found=%v warnings=%+v err=%v", id, found, warnings, err)
	}
}
