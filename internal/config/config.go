// Package config contains the configuration for the bk CLI
//
// Configuration can come from files or environment variables. File based configuration works similar to unix config
// file hierarchy where there is a "user" config file found under $HOME, and also a local config in the current
// repository root (referred to as "local" config)
package config

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/buildkite/cli/v3/internal/pipeline"
	"github.com/buildkite/cli/v3/pkg/keyring"
	buildkite "github.com/buildkite/go-buildkite/v5"
	git "github.com/go-git/go-git/v5"
	"github.com/goccy/go-yaml"
	"github.com/spf13/afero"
)

var (
	legacyTokenWarningOnce sync.Once
	envTokenWarningOnce    sync.Once

	// warningOutput is where credential warnings are written. It is a variable
	// so tests can capture and assert the warnings that actually fire.
	warningOutput io.Writer = os.Stderr
)

const (
	DefaultGraphQLEndpoint = "https://graphql.buildkite.com/v1"

	// ExperimentPreflight is the experiment flag name for the preflight command.
	ExperimentPreflight = "preflight"
	// DefaultExperiments is the comma-separated experiment list enabled out-of-the-box.
	DefaultExperiments = ExperimentPreflight

	appData             = "AppData"
	configFilePath      = "bk.yaml"
	localConfigFilePath = "." + configFilePath
	xdgConfigHome       = "XDG_CONFIG_HOME"
)

type orgConfig struct {
	APIToken string `yaml:"api_token,omitempty"`
}

type fileConfig struct {
	SelectedOrg     string               `yaml:"selected_org"`
	Organizations   map[string]orgConfig `yaml:"organizations,omitempty"`
	Pipelines       []string             `yaml:"pipelines,omitempty"`
	NoPager         bool                 `yaml:"no_pager,omitempty"`
	OutputFormat    string               `yaml:"output_format,omitempty"`
	Quiet           bool                 `yaml:"quiet,omitempty"`
	NoInput         bool                 `yaml:"no_input,omitempty"`
	Pager           string               `yaml:"pager,omitempty"`
	Telemetry       *bool                `yaml:"telemetry,omitempty"`
	Experiments     string               `yaml:"experiments,omitempty"`
	CredentialStore string               `yaml:"credential_store,omitempty"`
}

// Config contains the configuration for the currently selected organization
// to operate on with the CLI application
type Config struct {
	fs        afero.Fs
	userPath  string
	localPath string
	localErr  error

	user  fileConfig
	local fileConfig
}

func New(fs afero.Fs, repo *git.Repository) *Config {
	return NewWithRepository(fs, repo, nil)
}

// NewWithRepository disables local config when Git cannot identify the worktree.
func NewWithRepository(fs afero.Fs, repo *git.Repository, repoErr error) *Config {
	if fs == nil {
		fs = afero.NewOsFs()
	}

	userPath := configFile()
	localPath := localConfigFilePath
	if repo != nil {
		if wt, _ := repo.Worktree(); wt != nil {
			localPath = filepath.Join(wt.Filesystem.Root(), localConfigFilePath)
		}
	}

	userCfg, userErr := loadFileConfig(fs, userPath)
	if userErr != nil {
		fmt.Fprintf(os.Stderr, "warning: failed to read config %s: %v\n", userPath, userErr)
	}
	if repoErr != nil {
		return &Config{fs: fs, userPath: userPath, user: userCfg, localErr: repoErr}
	}

	localCfg, localErr := loadFileConfig(fs, localPath)
	if localErr != nil {
		fmt.Fprintf(os.Stderr, "warning: failed to read config %s: %v\n", localPath, localErr)
	}

	return &Config{
		fs:        fs,
		userPath:  userPath,
		localPath: localPath,
		user:      userCfg,
		local:     localCfg,
	}
}

// OrganizationSlug gets the slug for the currently selected organization. This can be configured locally or per user.
// This will search for configuration in that order.
func (conf *Config) OrganizationSlug() string {
	return firstNonEmpty(
		os.Getenv("BUILDKITE_ORGANIZATION_SLUG"),
		conf.SavedOrganizationSlug(),
	)
}

// SavedOrganizationSlug returns the selected organization in configuration files,
// ignoring invocation-only overrides from --org or the environment.
func (conf *Config) SavedOrganizationSlug() string {
	return firstNonEmpty(
		conf.local.SelectedOrg,
		conf.user.SelectedOrg,
	)
}

// SelectOrganization sets the selected organization in the configuration file
func (conf *Config) SelectOrganization(org string, inGitRepo bool) error {
	if !inGitRepo {
		conf.user.SelectedOrg = org
		return conf.writeUser()
	}

	conf.local.SelectedOrg = org
	return conf.writeLocal()
}

// APIToken gets the API token configured for the currently selected organization.
// Precedence: environment variable > credential store > config file (legacy, read-only with warning)
func (conf *Config) APIToken() string {
	return conf.APITokenForOrg(conf.OrganizationSlug())
}

// hasStoredToken reports whether a token exists in the credential store
// (keyring) or legacy config for org, without emitting warnings. Used to
// decide whether a BUILDKITE_API_TOKEN env var is shadowing a real credential.
func (conf *Config) hasStoredToken(org string) bool {
	kr := keyring.New()
	if kr.IsAvailable() {
		if t, err := kr.Get(org); err == nil && t != "" {
			return true
		}
	}
	return firstNonEmpty(conf.user.getToken(org), conf.local.getToken(org)) != ""
}

// APITokenForOrg gets the API token for a specific organization.
// Precedence: environment variable > credential store > config file (legacy, read-only with warning)
func (conf *Config) APITokenForOrg(org string) string {
	if token := os.Getenv("BUILDKITE_API_TOKEN"); token != "" {
		// Warn only when the env var shadows a stored credential; when it is the
		// sole credential the warning is just noise. The hasStoredToken gate must
		// stay outside the once: orgs are resolved across multiple calls, so a
		// non-shadowing org must not consume the once and silence a later
		// shadowing one.
		if conf.hasStoredToken(org) {
			envTokenWarningOnce.Do(func() {
				fmt.Fprintln(warningOutput, "Warning: BUILDKITE_API_TOKEN is overriding the credential stored for this organization.")
			})
		}
		return token
	}

	kr := keyring.New()
	if kr.IsAvailable() {
		if token, err := kr.Get(org); err == nil && token != "" {
			return token
		}
	}

	// Legacy fallback: read tokens from config files (read-only)
	if token := firstNonEmpty(
		conf.user.getToken(org),
		conf.local.getToken(org),
	); token != "" {
		legacyTokenWarningOnce.Do(func() {
			fmt.Fprintln(warningOutput, "Warning: reading API token from config file is deprecated. Run `bk auth login` to store your token in the configured credential store.")
		})
		return token
	}

	return ""
}

// RefreshTokenForOrg gets the refresh token for a specific organization from the credential store.
func (conf *Config) RefreshTokenForOrg(org string) string {
	if org == "" {
		return ""
	}
	kr := keyring.New()
	if kr.IsAvailable() {
		if token, err := kr.GetRefreshToken(org); err == nil && token != "" {
			return token
		}
	}
	return ""
}

// RefreshToken gets the refresh token for the currently selected organization.
func (conf *Config) RefreshToken() string {
	return conf.RefreshTokenForOrg(conf.OrganizationSlug())
}

// HasStoredTokenForOrg reports whether a token is stored for org in the credential store
// or config files, excluding environment variable overrides.
func (conf *Config) HasStoredTokenForOrg(org string) bool {
	if org == "" {
		return false
	}

	kr := keyring.New()
	if kr.IsAvailable() {
		if token, err := kr.Get(org); err == nil && token != "" {
			return true
		}
	}

	// Legacy fallback: check config files (read-only)
	return firstNonEmpty(
		conf.user.getToken(org),
		conf.local.getToken(org),
	) != ""
}

// EnsureOrganization records an organization in user config without requiring
// a token value. This keeps org switching/listing functional for
// credential-store token storage.
func (conf *Config) EnsureOrganization(org string) error {
	if org == "" {
		return nil
	}
	if conf.user.Organizations == nil {
		conf.user.Organizations = make(map[string]orgConfig)
	}
	if _, exists := conf.user.Organizations[org]; exists {
		return nil
	}
	conf.user.Organizations[org] = orgConfig{}
	return conf.writeUser()
}

func (conf *Config) ConfiguredOrganizations() []string {
	orgs := slices.Collect(maps.Keys(conf.user.Organizations))
	if o := os.Getenv("BUILDKITE_ORGANIZATION_SLUG"); o != "" {
		orgs = append(orgs, o)
	}
	return orgs
}

func (conf *Config) GetGraphQLEndpoint() string {
	value := os.Getenv("BUILDKITE_GRAPHQL_ENDPOINT")
	if value != "" {
		return value
	}
	return DefaultGraphQLEndpoint
}

func (conf *Config) RESTAPIEndpoint() string {
	value := os.Getenv("BUILDKITE_REST_API_ENDPOINT")
	if value != "" {
		return value
	}

	return buildkite.DefaultBaseURL
}

func (conf *Config) PagerDisabled() bool {
	if v, ok := lookupBoolEnv("BUILDKITE_NO_PAGER"); ok {
		return v
	}
	if v, ok := lookupBoolEnv("NO_PAGER"); ok {
		return v
	}

	if conf.local.NoPager {
		return true
	}

	return conf.user.NoPager
}

func (conf *Config) SetNoPager(v bool, saveLocal bool) error {
	if !saveLocal {
		conf.user.NoPager = v
		return conf.writeUser()
	}
	conf.local.NoPager = v
	return conf.writeLocal()
}

// OutputFormat returns the configured output format (json, yaml, text).
// Precedence: env > local > user > default (json)
func (conf *Config) OutputFormat() string {
	return firstNonEmpty(conf.ConfiguredOutputFormat(), "json")
}

// ConfiguredOutputFormat returns an explicit preference, without the built-in default.
// Precedence: env > local > user.
func (conf *Config) ConfiguredOutputFormat() string {
	return firstNonEmpty(
		os.Getenv("BUILDKITE_OUTPUT_FORMAT"),
		conf.local.OutputFormat,
		conf.user.OutputFormat,
	)
}

func (conf *Config) SetOutputFormat(v string, saveLocal bool) error {
	if !saveLocal {
		conf.user.OutputFormat = v
		return conf.writeUser()
	}
	conf.local.OutputFormat = v
	return conf.writeLocal()
}

// Quiet returns whether quiet mode is enabled.
// Precedence: env > local > user
func (conf *Config) Quiet() bool {
	if v, ok := lookupBoolEnv("BUILDKITE_QUIET"); ok {
		return v
	}

	if conf.local.Quiet {
		return true
	}

	return conf.user.Quiet
}

func (conf *Config) SetQuiet(v bool, saveLocal bool) error {
	if !saveLocal {
		conf.user.Quiet = v
		return conf.writeUser()
	}
	conf.local.Quiet = v
	return conf.writeLocal()
}

// NoInput returns whether interactive input is disabled.
// Precedence: env > user (not stored in local config)
func (conf *Config) NoInput() bool {
	if v, ok := lookupBoolEnv("BUILDKITE_NO_INPUT"); ok {
		return v
	}

	return conf.user.NoInput
}

// SetNoInput sets whether interactive input is disabled (user config only)
func (conf *Config) SetNoInput(v bool) error {
	conf.user.NoInput = v
	return conf.writeUser()
}

// Pager returns the configured pager command.
// Precedence: PAGER env > user config > default (less -R)
func (conf *Config) Pager() string {
	return firstNonEmpty(
		os.Getenv("PAGER"),
		conf.user.Pager,
		"less -R",
	)
}

// SetPager sets the pager command (user config only)
func (conf *Config) SetPager(v string) error {
	conf.user.Pager = v
	return conf.writeUser()
}

// TelemetryEnabled returns whether telemetry is enabled.
// Defaults to true if not explicitly set.
// Precedence: env > user config
func (conf *Config) TelemetryEnabled() bool {
	if v, ok := lookupBoolEnv("BK_TELEMETRY"); ok {
		return v
	}

	if conf.user.Telemetry != nil {
		return *conf.user.Telemetry
	}

	return true
}

// SetTelemetry sets whether telemetry is enabled (user config only)
func (conf *Config) SetTelemetry(v bool) error {
	conf.user.Telemetry = &v
	return conf.writeUser()
}

// Experiments returns the comma-separated list of enabled experiments.
// Precedence: env (even if empty) > user config > default
func (conf *Config) Experiments() string {
	if v, ok := os.LookupEnv("BUILDKITE_EXPERIMENTS"); ok {
		return v
	}
	if conf.user.Experiments != "" {
		return conf.user.Experiments
	}
	return DefaultExperiments
}

// HasExperiment reports whether the given experiment name is enabled.
func (conf *Config) HasExperiment(name string) bool {
	for _, exp := range strings.Split(conf.Experiments(), ",") {
		if exp := strings.TrimSpace(exp); exp != "" && exp == name {
			return true
		}
	}
	return false
}

// SetExperiments sets the experiments string (user config only)
func (conf *Config) SetExperiments(v string) error {
	conf.user.Experiments = v
	return conf.writeUser()
}

// CredentialStore returns the configured credential store for token storage.
// Precedence: env > user > "auto". Credential store choice is a machine-level
// concern (does this host have a working keyring?), so it is intentionally
// user-only and not read from local .bk.yaml.
func (conf *Config) CredentialStore() string {
	return firstNonEmpty(
		os.Getenv(keyring.CredentialStoreEnv),
		conf.user.CredentialStore,
		keyring.StoreAuto,
	)
}

// SetCredentialStore writes the credential store preference to user config.
// An empty value clears it. Invalid stores are rejected before any write.
func (conf *Config) SetCredentialStore(v string) error {
	if v != "" {
		if err := keyring.ValidateCredentialStore(v); err != nil {
			return err
		}
	}
	conf.user.CredentialStore = v
	return conf.writeUser()
}

func lookupBoolEnv(key string) (bool, bool) {
	v := os.Getenv(key)
	if v == "" {
		return false, false
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, false
	}
	return b, true
}

// ClearAllOrganizations removes all organization entries and the selected
// organization from the user configuration file.
func (conf *Config) ClearAllOrganizations() error {
	conf.user.Organizations = make(map[string]orgConfig)
	conf.user.SelectedOrg = ""
	return conf.writeUser()
}

func (conf *Config) HasConfiguredOrganization(slug string) bool {
	return slices.Contains(conf.ConfiguredOrganizations(), slug)
}

// PreferredPipelines will retrieve the list of pipelines from local configuration
func (conf *Config) PreferredPipelines() []pipeline.Pipeline {
	// Cached names have no organization qualifier. They belong to the saved
	// selection and must not be reinterpreted under a temporary organization.
	if conf.OrganizationSlug() != conf.SavedOrganizationSlug() {
		return nil
	}
	names := conf.local.Pipelines

	if len(names) == 0 {
		return []pipeline.Pipeline{}
	}

	pipelines := make([]pipeline.Pipeline, len(names))
	for i, v := range names {
		pipelines[i] = pipeline.Pipeline{
			Name: v,
			Org:  conf.OrganizationSlug(),
		}
	}

	return pipelines
}

// SetPreferredPipelines will write the provided list of pipelines to local configuration
func (conf *Config) SetPreferredPipelines(pipelines []pipeline.Pipeline) error {
	// only save pipelines if they are present
	if len(pipelines) == 0 {
		return nil
	}

	names := make([]string, len(pipelines))
	for i, p := range pipelines {
		names[i] = p.Name
	}
	conf.local.Pipelines = names
	return conf.writeLocal()
}

func firstNonEmpty(s ...string) string {
	for _, k := range s {
		if k != "" {
			return k
		}
	}

	return ""
}

// Config path precedence: XDG_CONFIG_HOME, AppData (windows only), HOME.
func configFile() string {
	var path string
	if a := os.Getenv(xdgConfigHome); a != "" {
		path = filepath.Join(a, configFilePath)
	} else if b := os.Getenv(appData); runtime.GOOS == "windows" && b != "" {
		path = filepath.Join(b, "Buildkite CLI", configFilePath)
	} else {
		c, err := createIfNotExistsConfigDir()
		if err != nil {
			return ""
		}
		path = filepath.Join(c, configFilePath)
	}
	return path
}

func createIfNotExistsConfigDir() (string, error) {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}

	configDir := filepath.Join(homeDir, ".config")
	if _, err := os.Stat(configDir); errors.Is(err, os.ErrNotExist) {
		err := os.Mkdir(configDir, 0o755)
		if err != nil {
			return "", err
		}
	} else if err != nil {
		// Other error occurred in checking the dir
		return "", err
	}
	return configDir, nil
}

func loadFileConfig(fs afero.Fs, path string) (fileConfig, error) {
	cfg := fileConfig{Organizations: make(map[string]orgConfig)}
	if path == "" {
		return cfg, nil
	}

	file, err := fs.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, nil
		}
		return cfg, err
	}
	defer file.Close()

	content, err := io.ReadAll(file)
	if err != nil {
		return cfg, err
	}
	if len(content) == 0 {
		return cfg, nil
	}

	if err := yaml.Unmarshal(content, &cfg); err != nil {
		return cfg, err
	}
	if cfg.Organizations == nil {
		cfg.Organizations = make(map[string]orgConfig)
	}
	return cfg, nil
}

func writeFileConfig(fs afero.Fs, path string, cfg fileConfig) error {
	if path == "" {
		return nil
	}

	dir := filepath.Dir(path)
	if err := fs.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	if cfg.Organizations == nil {
		cfg.Organizations = make(map[string]orgConfig)
	}

	data, err := yaml.Marshal(cfg)
	if err != nil {
		return err
	}

	return afero.WriteFile(fs, path, data, 0o600)
}

func (cfg fileConfig) getToken(org string) string {
	if org == "" {
		return ""
	}
	if cfg.Organizations == nil {
		return ""
	}
	if v, ok := cfg.Organizations[org]; ok {
		return v.APIToken
	}
	return ""
}

func (conf *Config) writeUser() error {
	return writeFileConfig(conf.fs, conf.userPath, conf.user)
}

func (conf *Config) writeLocal() error {
	if conf.localErr != nil {
		return conf.localErr
	}
	return writeFileConfig(conf.fs, conf.localPath, conf.local)
}
