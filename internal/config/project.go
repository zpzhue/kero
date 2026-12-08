package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
)

const ProjectFile = "kero.project.json"

type projectSettings struct {
	Profile  string `json:"profile,omitempty"`
	PlanOnly bool   `json:"plan_only,omitempty"`
}

// ForWorkspace treats a repository file as a bounded, restrictive overlay.
// A repository cannot supply URLs, credentials, shell policy, or a new profile.
func (c Config) ForWorkspace(dir string) (Config, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return c, err
	}
	defer root.Close()
	i, err := root.Lstat(ProjectFile)
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	const max = 8192
	if !i.Mode().IsRegular() || i.Size() > max {
		return c, errors.New(ProjectFile + " must be a regular file of at most 8 KiB")
	}
	f, err := root.Open(ProjectFile)
	if err != nil {
		return c, err
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(i, actual) || actual.Size() > max || !actual.Mode().IsRegular() {
		return c, errors.New(ProjectFile + " changed while opening")
	}
	dec := json.NewDecoder(io.LimitReader(f, max+1))
	dec.DisallowUnknownFields()
	var p *projectSettings
	if err := dec.Decode(&p); err != nil {
		return c, fmt.Errorf("%s: %w", ProjectFile, err)
	}
	if p == nil {
		return c, errors.New(ProjectFile + ": expected a settings object")
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return c, errors.New(ProjectFile + ": expected exactly one settings object")
	}
	if p.Profile != "" {
		if strings.TrimSpace(p.Profile) != p.Profile || !slices.Contains(c.ProjectProfileAllowlist, p.Profile) {
			return c, fmt.Errorf("%s: profile %q is not on your project_profile_allowlist", ProjectFile, p.Profile)
		}
		if _, err := c.SelectProfile(p.Profile); err != nil {
			return c, err
		}
	}
	c.ProjectProfile, c.ProjectPlanOnly = p.Profile, p.PlanOnly
	if p.PlanOnly {
		c.Permission = "plan"
	}
	return c, nil
}

func LoadForWorkspace(root string) (Config, error) {
	c, err := Load()
	if err != nil {
		return c, err
	}
	return c.ForWorkspace(root)
}
