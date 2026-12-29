//go:build !darwin

package state

func volumeUUID(string) (string, error) { return "", nil }
