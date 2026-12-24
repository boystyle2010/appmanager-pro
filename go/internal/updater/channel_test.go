package updater

import "testing"

func TestBlockPythonSwitch(t *testing.T) {
	if !blockPythonSwitch("latest", true, true) || !blockPythonSwitch("Stable", true, true) {
		t.Fatal("python channel of this app must be blocked once secrets are sealed")
	}
	if blockPythonSwitch("latest", true, false) || blockPythonSwitch("latest", false, true) {
		t.Fatal("block only this app, and only after sealing")
	}
	if blockPythonSwitch("", true, true) || blockPythonSwitch("beta", true, true) || blockPythonSwitch("go", true, true) {
		t.Fatal("same-channel and Go tags stay allowed")
	}
}
