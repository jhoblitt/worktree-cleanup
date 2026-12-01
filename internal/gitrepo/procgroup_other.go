//go:build !unix

package gitrepo

import "os/exec"

// ownProcessGroup does nothing where there are no unix process groups.
func ownProcessGroup(*exec.Cmd) {}
