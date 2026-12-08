package config

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

var ErrCancelled = errors.New("configuration cancelled")

type Config struct {
	BaseURL    string `json:"base_url"`
	Model      string `json:"model"`
	APIKeyEnv  string `json:"api_key_env,omitempty"`
	Permission string `json:"permission"`

	DefaultProfile          string             `json:"default_profile,omitempty"`
	Profiles                map[string]Profile `json:"profiles,omitempty"`
	Routing                 RoutingConfig      `json:"routing,omitzero"`
	ProjectProfileAllowlist []string           `json:"project_profile_allowlist,omitempty"`
	ReviewProfile           string             `json:"review_profile,omitempty"`
	ProjectProfile          string             `json:"-"`
	ProjectPlanOnly         bool               `json:"-"`
}

func Path() (string, error) {
	d, e := os.UserConfigDir()
	if e != nil {
		return "", e
	}
	return filepath.Join(d, "kero", "config.json"), nil
}
func Load() (Config, error) {
	var c Config
	p, e := Path()
	if e != nil {
		return c, e
	}
	b, e := os.ReadFile(p)
	if e != nil {
		return c, e
	}
	if e = json.Unmarshal(b, &c); e != nil {
		return c, e
	}
	if e = c.Validate(); e != nil {
		return c, e
	}
	c.applyDefaultProfile()
	return c, nil
}
func (c Config) Validate() error {
	defaultName := c.defaultProfileName()
	if _, e := c.SelectProfile(defaultName); e != nil {
		return e
	}
	for _, name := range c.ProfileNames() {
		if name == "" {
			return errors.New("profile names must be nonempty and have no surrounding whitespace")
		}
		if name == defaultName {
			continue
		}
		if _, e := c.SelectProfile(name); e != nil {
			return e
		}
	}
	if e := c.validateRouting(); e != nil {
		return e
	}
	for _, name := range c.ProjectProfileAllowlist {
		if name == "" {
			return errors.New("project_profile_allowlist requires nonempty profile names")
		}
		if _, err := c.SelectProfile(name); err != nil {
			return fmt.Errorf("project_profile_allowlist: %w", err)
		}
	}
	if c.ReviewProfile != "" {
		if _, err := c.SelectProfile(c.ReviewProfile); err != nil {
			return fmt.Errorf("review_profile: %w", err)
		}
	}
	if !validPermission(c.Permission) {
		return errors.New("permission must be ask, workspace, plan, or auto")
	}
	return nil
}

func validPermission(mode string) bool {
	switch mode {
	case "ask", "workspace", "plan", "auto":
		return true
	default:
		return false
	}
}
func Save(c Config) error {
	if e := c.Validate(); e != nil {
		return e
	}
	c.applyDefaultProfile()
	p, e := Path()
	if e != nil {
		return e
	}
	if e = os.MkdirAll(filepath.Dir(p), 0700); e != nil {
		return e
	}
	b, e := json.MarshalIndent(c, "", "  ")
	if e != nil {
		return e
	}
	f, e := os.CreateTemp(filepath.Dir(p), ".config-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if e = f.Chmod(0600); e == nil {
		_, e = f.Write(append(b, '\n'))
	}
	if closeErr := f.Close(); e == nil {
		e = closeErr
	}
	if e != nil {
		return e
	}
	return os.Rename(f.Name(), p)
}

// Configure guides the first run or edits the current default profile.
// An input error, including EOF, cancels without saving.
func Configure(in *bufio.Reader, old Config) (Config, error) {
	c := old
	name := c.defaultProfileName()
	profile, named := c.Profiles[name]
	if !named {
		profile = Profile{BaseURL: c.BaseURL, Model: c.Model, APIKeyEnv: c.APIKeyEnv}
	}
	var err error
	if profile, err = configureProfile(in, profile, false); err != nil {
		return old, err
	}
	if c.Permission, err = configurePermission(in, c.Permission); err != nil {
		return old, err
	}
	c.BaseURL, c.Model, c.APIKeyEnv = profile.BaseURL, profile.Model, profile.APIKeyEnv
	if named {
		c.Profiles = maps.Clone(c.Profiles)
		c.Profiles[name] = profile
		c.DefaultProfile = name
	}
	if err = Save(c); err != nil {
		return old, err
	}
	return c, nil
}

// ConfigureMenu manages profiles and permissions in one session. Changes are
// saved only when the user selects save; EOF or cancellation discards them.
func ConfigureMenu(in *bufio.Reader, old Config) (Config, error) {
	if len(old.Profiles) == 0 && old.BaseURL == "" && old.Model == "" {
		return Configure(in, old)
	}
	c := old
	c.Profiles = maps.Clone(old.Profiles)
	if c.Profiles == nil {
		c.Profiles = make(map[string]Profile)
	}
	if c.hasLegacyProfile() {
		if _, exists := c.Profiles[legacyProfile]; !exists {
			c.Profiles[legacyProfile] = Profile{BaseURL: c.BaseURL, Model: c.Model, APIKeyEnv: c.APIKeyEnv}
		}
	}
	c.DefaultProfile = old.defaultProfileName()
	for {
		fmt.Printf("\nProfiles: %s (default: %s)\n", strings.Join(c.ProfileNames(), ", "), c.DefaultProfile)
		fmt.Println("1. Edit or add a profile  2. Select default  3. Change permission  4. Save  0. Cancel")
		choice, err := readConfigLine(in, "Choose", "")
		if err != nil {
			return old, err
		}
		switch choice {
		case "1":
			name, err := askConfig(in, "Profile name (existing or new)", c.DefaultProfile, false, func(s string) string {
				if s == "" {
					return "profile name cannot be empty"
				}
				return ""
			})
			if err != nil {
				return old, err
			}
			profile, err := configureProfile(in, c.Profiles[name], true)
			if err != nil {
				return old, err
			}
			c.Profiles[name] = profile
		case "2":
			name, err := askConfig(in, "Default profile name", c.DefaultProfile, false, func(s string) string {
				if _, ok := c.Profiles[s]; !ok {
					return "profile not found; choose a name from the list"
				}
				return ""
			})
			if err != nil {
				return old, err
			}
			c.DefaultProfile = name
		case "3":
			permission, err := configurePermission(in, c.Permission)
			if err != nil {
				return old, err
			}
			c.Permission = permission
		case "4":
			c.applyDefaultProfile()
			if err := Save(c); err != nil {
				return old, err
			}
			return c, nil
		case "0":
			return old, ErrCancelled
		default:
			fmt.Println("Enter 0, 1, 2, 3 or 4.")
		}
	}
}

func readConfigLine(in *bufio.Reader, label, value string) (string, error) {
	if value == "" {
		value = "not set"
	}
	fmt.Printf("%s [%s]: ", label, value)
	s, err := in.ReadString('\n')
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(s), nil
}

func askConfig(in *bufio.Reader, label, value string, clear bool, validate func(string) string) (string, error) {
	for {
		s, err := readConfigLine(in, label, value)
		if err != nil {
			return "", err
		}
		if s == "" {
			s = value
		} else if clear && s == "-" {
			s = ""
		}
		if reason := validate(s); reason != "" {
			fmt.Println("Invalid input: " + reason + "; try again.")
			continue
		}
		return s, nil
	}
}

func configureProfile(in *bufio.Reader, p Profile, context bool) (Profile, error) {
	var err error
	fmt.Println("Configure the model service. Press Enter to keep the value in brackets; required fields must be set.")
	p.BaseURL, err = askConfig(in, "Service URL (required; e.g. https://api.openai.com/v1 or http://localhost:11434/v1)", p.BaseURL, false, func(s string) string {
		if (Profile{BaseURL: s, Model: "model"}).validate() != nil {
			return "enter an HTTP(S) URL without credentials, query or fragment"
		}
		return ""
	})
	if err != nil {
		return p, err
	}
	p.Model, err = askConfig(in, "Model ID (required; e.g. gpt-4o)", p.Model, false, func(s string) string {
		if strings.TrimSpace(s) == "" {
			return "model ID cannot be empty"
		}
		return ""
	})
	if err != nil {
		return p, err
	}
	fmt.Println("Store the API key in an environment variable; enter only its name here. Leave empty for no authentication, or enter - to clear it.")
	p.APIKeyEnv, err = askConfig(in, "API key environment variable name (optional; e.g. OPENAI_API_KEY)", p.APIKeyEnv, true, func(s string) string {
		if strings.ContainsAny(s, "=\x00") {
			return "environment variable name cannot contain = or NUL"
		}
		return ""
	})
	if err != nil {
		return p, err
	}
	if context {
		value, e := askConfig(in, "Context token limit (0 for discovery; defaults to 32768)", strconv.Itoa(p.ContextTokens), false, func(s string) string {
			n, e := strconv.Atoi(s)
			if e != nil || n < 0 {
				return "enter a nonnegative integer"
			}
			return ""
		})
		if e != nil {
			return p, e
		}
		p.ContextTokens, _ = strconv.Atoi(value)
	}
	return p, nil
}

func configurePermission(in *bufio.Reader, current string) (string, error) {
	if current == "" {
		current = "ask"
	}
	fmt.Println("Permissions: ask confirms edits and commands; workspace allows workspace edits but confirms commands; plan blocks edits and commands; auto allows both (commands can access outside the workspace).")
	return askConfig(in, "Permission mode (ask / workspace / plan / auto)", current, false, func(s string) string {
		if validPermission(s) {
			return ""
		}
		return "choose ask, workspace, plan, or auto"
	})
}
