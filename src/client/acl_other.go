//go:build !windows

package main

func checkWindowsSensitiveACL(string) error { return nil }
