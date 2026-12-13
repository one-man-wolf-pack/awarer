//go:build !windows

package fsx

// nativeNameProblem is empty off Windows: every byte but "/" and NUL may appear in a
// name there, and a name read from a listing or recorded from one holds neither.
func nativeNameProblem(string) string { return "" }
