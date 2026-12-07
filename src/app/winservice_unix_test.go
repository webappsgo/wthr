//go:build !windows
// +build !windows

package app

import "testing"

func TestRunAsWindowsServiceIsFalseOnUnix(t *testing.T) {
	called := false
	if runAsWindowsService(func() { called = true }) || called {
		t.Fatal("runAsWindowsService must not invoke the service callback on Unix")
	}
}
