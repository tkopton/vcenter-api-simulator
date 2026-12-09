//go:build !unix

package scratch

import "os"

// tempEnv is the variable os.TempDir reads first.
const tempEnv = "TMP"

// canClaim is false: without a lock that dies with the process there is no
// telling a killed run's directory from a live one's, so no directory is
// ever taken over and every process gets one of its own.
const canClaim = false

func openDir(path string) (*os.File, error) { return os.Open(path) }

func tryLock(*os.File) (bool, error) { return false, nil }

func ownedByUs(os.FileInfo) bool { return false }
