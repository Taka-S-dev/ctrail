package engine

import "testing"

func TestIsTeardownName(t *testing.T) {
	for name, want := range map[string]bool{
		"unregister_filesystem": true, "unregisterHandler": true, "del_timer": true, "list_del": true,
		"remove_proc_entry": true, "device_destroy": true, "pgaio_cancel": true,
		"register_filesystem": false, "delay_ms": false, "model_set": false, "kfree": false, "add_timer": false,
	} {
		if got := isTeardownName(name); got != want {
			t.Errorf("isTeardownName(%q) = %v, want %v", name, got, want)
		}
	}
}
