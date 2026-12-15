package session

import "testing"

func TestManagerLifecycle(t *testing.T) {
	manager := NewManager()
	sess, err := manager.Create("admin", true)
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if sess.ID == "" || sess.CSRF == "" || sess.Username != "admin" || !sess.MustChangePassword {
		t.Fatalf("session = %+v", sess)
	}
	if got, ok := manager.Get(sess.ID); !ok || got.Username != "admin" {
		t.Fatalf("Get() = %+v/%v", got, ok)
	}
	if manager.Len() != 1 {
		t.Fatalf("Len() = %d, want 1", manager.Len())
	}

	other, err := manager.Create("admin", false)
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if removed := manager.DeleteByUsername("admin"); removed != 2 {
		t.Fatalf("DeleteByUsername() = %d, want 2", removed)
	}
	if _, ok := manager.Get(sess.ID); ok {
		t.Fatal("deleted session still readable")
	}
	if _, ok := manager.Get(other.ID); ok {
		t.Fatal("deleted second session still readable")
	}
	if manager.Len() != 0 {
		t.Fatalf("Len() after delete = %d, want 0", manager.Len())
	}
}
