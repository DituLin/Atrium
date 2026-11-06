package main

import "testing"

func TestListenIsLoopbackOnly(t *testing.T) {
	for _, s := range []string{"0.0.0.0:8790", ":8790", "example.com:8790", "127.0.0.1:0", "127.0.0.1:99999"} {
		if validateListen(s) == nil {
			t.Fatalf("unsafe listen %s", s)
		}
	}
	for _, s := range []string{"127.0.0.1:8790", "[::1]:8790"} {
		if validateListen(s) != nil {
			t.Fatalf("valid listen %s", s)
		}
	}
}
func TestInitRefusesOverwrite(t *testing.T) {
	dir := t.TempDir() + "/private"
	if err := initialize(dir, dir+"/config.json"); err != nil {
		t.Fatal(err)
	}
	if err := initialize(dir, dir+"/config.json"); err == nil {
		t.Fatal("overwrote configuration")
	}
}
