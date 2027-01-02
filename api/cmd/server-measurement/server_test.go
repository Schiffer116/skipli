package main

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestListensOnlyForTheProcessWithThePort(t *testing.T) {
	for _, network := range []string{"tcp4", "tcp"} {
		listener, err := net.Listen(network, ":0")
		if err != nil {
			t.Fatal(err)
		}
		defer listener.Close()
		_, port, _ := net.SplitHostPort(listener.Addr().String())
		other := exec.Command("sleep", "10")
		if err := other.Start(); err != nil {
			t.Fatal(err)
		}
		defer other.Wait()
		defer other.Process.Kill()

		for pid, want := range map[int]bool{os.Getpid(): true, other.Process.Pid: false} {
			if got, err := listens(pid, port); err != nil || got != want {
				t.Errorf("%s, process %d of %d: got %v, %v; want %v", network, pid, os.Getpid(), got, err, want)
			}
		}
		listener.Close()
		if got, err := listens(os.Getpid(), port); err != nil || got {
			t.Errorf("%s, closed: got %v, %v", network, got, err)
		}
	}
}

// Another program's test server can take the port between the choice of it and
// the start of the API.
func TestStartServerRefusesAnotherProgramsServer(t *testing.T) {
	if exec.Command("systemd-run", "--user", "--scope", "--quiet", "true").Run() != nil {
		t.Skip("needs systemd with a user session")
	}
	stranger := httptest.NewServer(http.NotFoundHandler())
	defer stranger.Close()
	address := stranger.Listener.Addr().String()
	_, port, _ := net.SplitHostPort(address)

	// Like an API that is still starting.
	starting := filepath.Join(t.TempDir(), "starting")
	if err := os.WriteFile(starting, []byte("#!/bin/sh\nexec sleep 10\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	api, err := startServerAt(address, starting, 0, &standIn{})
	if err == nil {
		api.stop()
		t.Fatal("measures another program's server")
	}
	if !strings.Contains(err.Error(), "another program answers on port "+port) {
		t.Errorf("got %v", err)
	}
	if _, err := startServerAt("127.0.0.1:1", "true", 0, &standIn{}); err == nil || !strings.Contains(err.Error(), "ended while starting") {
		t.Errorf("a server that ends: got %v", err)
	}
}
