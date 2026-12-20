package docker

import "testing"

func TestBindCoversSelfChildParent(t *testing.T) {
	if !bindCovers("/data", "/data") || !bindCovers("/data/", "/data") || !bindCovers("/data", "/data/") {
		t.Fatal("self")
	}
	if !bindCovers("/data", "/data/app") {
		t.Fatal("parent should cover child")
	}
	if !bindCovers("/data/app", "/data") {
		t.Fatal("child should cover parent")
	}
	if bindCovers("/data/apple", "/data/app") || bindCovers("/data/app", "/data/apple") {
		t.Fatal("prefix without slash boundary")
	}
	if bindCovers("", "/data") || bindCovers("/data", "") {
		t.Fatal("empty")
	}
}
