// Package forge defines the forge-neutral vocabulary shared by the GitHub and
// GitLab clients and the cleanup engine: which project a remote names, and
// which pull or merge requests a commit belongs to.
package forge

import (
	"errors"
	"fmt"
)

// Kind identifies the forge software a project is hosted on.
type Kind int

const (
	// GitHub is github.com or a GitHub Enterprise Server host.
	GitHub Kind = iota + 1
	// GitLab is gitlab.com or a self-managed GitLab host.
	GitLab
)

// String returns the forge name.
func (k Kind) String() string {
	switch k {
	case GitHub:
		return "github"
	case GitLab:
		return "gitlab"
	default:
		return fmt.Sprintf("Kind(%d)", int(k))
	}
}

// Project is one repository on a forge.
type Project struct {
	Kind Kind
	// Host is the forge's hostname, without scheme or port.
	Host string
	// Path is the repository's full path on that host: "owner/repo" on
	// GitHub, "group/subgroup/project" on GitLab.
	Path string
}

// String returns the project as host/path.
func (p Project) String() string {
	return p.Host + "/" + p.Path
}

// State is the lifecycle state of a pull or merge request.
type State int

const (
	// Open covers every state in which the change may still merge,
	// including GitLab's locked.
	Open State = iota + 1
	// Merged means the change was merged.
	Merged
	// Closed means the change was closed without merging.
	Closed
)

// String returns the lowercase state name.
func (s State) String() string {
	switch s {
	case Open:
		return "open"
	case Merged:
		return "merged"
	case Closed:
		return "closed"
	default:
		return fmt.Sprintf("State(%d)", int(s))
	}
}

// Change is a GitHub pull request or a GitLab merge request.
type Change struct {
	// Number is the PR number or the MR iid.
	Number int
	State  State
	// Head is the full SHA of the change's head commit.
	Head string
	// URL is the change's web page.
	URL string
}

var (
	// ErrProjectNotFound reports that the forge has no such project, or
	// that the credentials in use cannot see it.
	ErrProjectNotFound = errors.New("project not found")
	// ErrCommitUnknown reports that the project does not hold the commit,
	// typically because it was never pushed there.
	ErrCommitUnknown = errors.New("commit unknown to project")
)
