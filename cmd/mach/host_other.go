//go:build !darwin

package main

func hostMemoryBytes() uint64         { return 0 }
func freeBytes(string) (uint64, bool) { return 0, false }
func peerPID(string) uint32           { return 0 }
