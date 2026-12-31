//go:build !linux

package main

func previousKey(string) string       { return "" }
func rememberKey(string, string) bool { return false }
func forgetKey(string)                {}
