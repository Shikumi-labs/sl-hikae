package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type Config struct {
	Repository Repository `yaml:"repository"`
	Sources    []Source   `yaml:"sources"`
	Schedule   Schedule   `yaml:"schedule"`
	Retention  Retention  `yaml:"retention"`
	Notify     Notify     `yaml:"notify"`
}

// ValidateScratchServers is the configuration check: every scratch setting must
// resolve and must not target its source server.
func (cfg Config) ValidateScratchServers() error { return cfg.validateScratchServers(true) }

// RejectSharedScratchServers guards a run. Only a scratch URL that targets its
// source server stops it: an unavailable URL must not stop backups, and leaves
// that source unverified.
func (cfg Config) RejectSharedScratchServers() error { return cfg.validateScratchServers(false) }

// ScratchAvailable reports whether the scratch URL reference resolves to a value.
func (src Source) ScratchAvailable() bool {
	if src.Verify == nil {
		return false
	}
	value, err := referencedURL(src.Verify.ScratchURLFile, src.Verify.ScratchURLEnv)
	return err == nil && value != ""
}

func (cfg Config) validateScratchServers(strict bool) error {
	for _, src := range cfg.Sources {
		if src.Type != "postgres" || src.Verify == nil || (src.Verify.ScratchURLFile == "" && src.Verify.ScratchURLEnv == "") {
			continue
		}
		source, err := referencedURL(src.URLFile, src.URLEnv)
		if err != nil {
			if !strict {
				continue
			}
			return fmt.Errorf("Postgres source %q URL is unavailable", src.Name)
		}
		scratch, err := referencedURL(src.Verify.ScratchURLFile, src.Verify.ScratchURLEnv)
		if err != nil {
			if !strict {
				continue
			}
			return fmt.Errorf("Postgres source %q scratch URL is unavailable", src.Name)
		}
		a, errA := url.Parse(source)
		b, errB := url.Parse(scratch)
		if errA != nil || errB != nil {
			if !strict {
				continue
			}
			return fmt.Errorf("Postgres source %q URL is invalid", src.Name)
		}
		port := func(u *url.URL) string {
			if u.Port() == "" {
				return "5432"
			}
			return u.Port()
		}
		if strings.EqualFold(a.Hostname(), b.Hostname()) && port(a) == port(b) {
			return fmt.Errorf("Postgres source %q scratch server must differ from the source server", src.Name)
		}
	}
	return nil
}

func referencedURL(file, env string) (string, error) {
	if file != "" {
		data, err := os.ReadFile(file)
		return strings.TrimSpace(string(data)), err
	}
	value, ok := os.LookupEnv(env)
	if !ok || value == "" {
		return "", errors.New("URL is unavailable")
	}
	return value, nil
}

type Repository struct {
	S3           S3Config    `yaml:"s3"`
	PasswordFile string      `yaml:"password_file"`
	PasswordEnv  string      `yaml:"password_env"`
	ObjectLock   *ObjectLock `yaml:"object_lock"`
}

type S3Config struct {
	Bucket   string `yaml:"bucket"`
	Region   string `yaml:"region"`
	Prefix   string `yaml:"prefix"`
	Endpoint string `yaml:"endpoint"`
}

type ObjectLock struct {
	Mode   string `yaml:"mode"`
	Period string `yaml:"period"`
}

type Source struct {
	Name    string   `yaml:"name"`
	Type    string   `yaml:"type"`
	Path    string   `yaml:"path"`
	Exclude []string `yaml:"exclude"`
	URLFile string   `yaml:"url_file"`
	URLEnv  string   `yaml:"url_env"`
	Before  []string `yaml:"before"`
	After   []string `yaml:"after"`
	Verify  *Verify  `yaml:"verify"`
}

type Verify struct {
	ScratchURLFile string  `yaml:"scratch_url_file"`
	ScratchURLEnv  string  `yaml:"scratch_url_env"`
	Queries        []Query `yaml:"queries"`
}

type Query struct {
	Name    string `yaml:"name"`
	SQL     string `yaml:"sql"`
	MinRows int    `yaml:"min_rows"`
}

type Schedule struct {
	Backup string `yaml:"backup"`
	Verify string `yaml:"verify"`
}

type Retention struct {
	Daily   int `yaml:"daily"`
	Weekly  int `yaml:"weekly"`
	Monthly int `yaml:"monthly"`
}

type Notify struct {
	WebhookURLFile string `yaml:"webhook_url_file"`
	WebhookURLEnv  string `yaml:"webhook_url_env"`
	PingURLFile    string `yaml:"ping_url_file"`
	PingURLEnv     string `yaml:"ping_url_env"`
}

var (
	keyNameRE    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]{0,63}$`)
	sourceNameRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	envNameRE    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	lineRE       = regexp.MustCompile(`(?i)line ([0-9]+)`)
)

var allowedKeys = map[string]map[string]bool{
	"":                           {"repository": true, "sources": true, "schedule": true, "retention": true, "notify": true},
	"repository":                 {"s3": true, "password_file": true, "password_env": true, "object_lock": true},
	"repository.s3":              {"bucket": true, "region": true, "prefix": true, "endpoint": true},
	"repository.object_lock":     {"mode": true, "period": true},
	"sources[]":                  {"name": true, "type": true, "path": true, "exclude": true, "url_file": true, "url_env": true, "before": true, "after": true, "verify": true},
	"sources[].verify":           {"scratch_url_file": true, "scratch_url_env": true, "queries": true},
	"sources[].verify.queries[]": {"name": true, "sql": true, "min_rows": true},
	"schedule":                   {"backup": true, "verify": true},
	"retention":                  {"daily": true, "weekly": true, "monthly": true},
	"notify":                     {"webhook_url_file": true, "webhook_url_env": true, "ping_url_file": true, "ping_url_env": true},
}

// LoadFile reads and validates the YAML configuration without changing any files.
func LoadFile(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("cannot read configuration file: %w", err)
	}
	return Parse(data)
}

// Parse validates strict YAML keys and Hikae's cross-field configuration rules.
func Parse(data []byte) (Config, error) {
	var document yaml.Node
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(&document); err != nil {
		return Config{}, safeYAMLError(err)
	}
	var trailing yaml.Node
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return Config{}, fmt.Errorf("configuration must contain one YAML document")
		}
		return Config{}, safeYAMLError(err)
	}

	var problems []string
	if len(document.Content) != 1 || document.Content[0].Kind != yaml.MappingNode {
		return Config{}, fmt.Errorf("configuration must be a YAML mapping")
	}
	checkMapping(document.Content[0], "", &problems)
	checkDuplicates(document.Content[0], &problems)

	var cfg Config
	if err := document.Decode(&cfg); err != nil {
		problems = append(problems, safeYAMLError(err).Error())
	}
	applyDefaults(&cfg)
	validateConfig(&cfg, document.Content[0], &problems)
	if len(problems) != 0 {
		return Config{}, errors.New(strings.Join(problems, "\n"))
	}
	return cfg, nil
}

func safeYAMLError(err error) error {
	message := err.Error()
	if strings.Contains(message, "field ") && strings.Contains(message, " not found") {
		// Unknown keys are reported separately with their YAML line and a safe key name.
		return fmt.Errorf("invalid configuration value%s", errorLineSuffix(message))
	}
	return fmt.Errorf("invalid YAML%s", errorLineSuffix(message))
}

func errorLineSuffix(message string) string {
	match := lineRE.FindStringSubmatch(message)
	if len(match) == 2 {
		return " at line " + match[1]
	}
	return ""
}

func checkMapping(node *yaml.Node, path string, problems *[]string) {
	if node.Kind != yaml.MappingNode {
		return
	}
	allowed := allowedKeys[path]
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]
		name := key.Value
		if !allowed[name] {
			if keyNameRE.MatchString(name) {
				*problems = append(*problems, fmt.Sprintf("line %d: unknown key %q", key.Line, name))
			} else {
				*problems = append(*problems, fmt.Sprintf("line %d: unknown key", key.Line))
			}
			continue
		}
		childPath := name
		if path != "" {
			childPath = path + "." + name
		}
		switch value.Kind {
		case yaml.SequenceNode:
			childPath += "[]"
			for _, item := range value.Content {
				checkMapping(item, childPath, problems)
			}
		case yaml.MappingNode:
			checkMapping(value, childPath, problems)
		}
	}
}

func checkDuplicates(node *yaml.Node, problems *[]string) {
	if node.Kind == yaml.MappingNode {
		seen := make(map[string]bool, len(node.Content)/2)
		for i := 0; i+1 < len(node.Content); i += 2 {
			key, value := node.Content[i], node.Content[i+1]
			if seen[key.Value] {
				*problems = append(*problems, fmt.Sprintf("line %d: duplicate key %q", key.Line, key.Value))
			}
			seen[key.Value] = true
			checkDuplicates(value, problems)
		}
	} else {
		for _, child := range node.Content {
			checkDuplicates(child, problems)
		}
	}
}

func applyDefaults(cfg *Config) {
	if cfg.Schedule.Backup == "" {
		cfg.Schedule.Backup = "daily"
	}
	if cfg.Schedule.Verify == "" {
		cfg.Schedule.Verify = "monthly"
	}
	if cfg.Retention.Daily == 0 {
		cfg.Retention.Daily = 7
	}
	if cfg.Retention.Weekly == 0 {
		cfg.Retention.Weekly = 4
	}
	if cfg.Retention.Monthly == 0 {
		cfg.Retention.Monthly = 12
	}
}

func validateConfig(cfg *Config, root *yaml.Node, problems *[]string) {
	if cfg.Repository.S3.Bucket == "" {
		*problems = append(*problems, fmt.Sprintf("line %d: repository.s3.bucket is required", childLine(root, "repository")))
	}
	if cfg.Repository.PasswordFile != "" && cfg.Repository.PasswordEnv != "" {
		*problems = append(*problems, fmt.Sprintf("line %d: set only one of repository.password_file or repository.password_env", childLine(root, "repository")))
	}
	if cfg.Repository.PasswordEnv != "" && !envNameRE.MatchString(cfg.Repository.PasswordEnv) {
		*problems = append(*problems, fmt.Sprintf("line %d: repository.password_env must name an environment variable", childLine(root, "repository")))
	}
	if cfg.Repository.PasswordFile != "" {
		validateSecretFile(cfg.Repository.PasswordFile, "repository.password_file", childLine(root, "repository"), problems)
	}
	if lock := cfg.Repository.ObjectLock; lock != nil {
		validateObjectLock(lock, root, problems)
	}
	if len(cfg.Sources) == 0 {
		*problems = append(*problems, fmt.Sprintf("line %d: at least one source is required", childLine(root, "sources")))
	}
	seen := make(map[string]bool, len(cfg.Sources))
	for i := range cfg.Sources {
		source := &cfg.Sources[i]
		line := sourceLine(root, i)
		if source.Name == "" {
			*problems = append(*problems, fmt.Sprintf("line %d: source name is required", line))
		} else if !sourceNameRE.MatchString(source.Name) || source.Name == "hikae-restore-history" {
			*problems = append(*problems, fmt.Sprintf("line %d: source name must match [A-Za-z0-9_-]{1,64} and cannot be reserved", line))
		} else if seen[source.Name] {
			*problems = append(*problems, fmt.Sprintf("line %d: duplicate source name %q", line, source.Name))
		}
		seen[source.Name] = true
		validateSource(source, line, problems)
	}
	validateInterval(cfg.Schedule.Backup, "schedule.backup", childLine(root, "schedule"), problems)
	validateInterval(cfg.Schedule.Verify, "schedule.verify", childLine(root, "schedule"), problems)
	for field, value := range map[string]int{"retention.daily": cfg.Retention.Daily, "retention.weekly": cfg.Retention.Weekly, "retention.monthly": cfg.Retention.Monthly} {
		if value < 0 {
			*problems = append(*problems, fmt.Sprintf("line %d: %s cannot be negative", childLine(root, "retention"), field))
		}
	}
	validateNotify(&cfg.Notify, childLine(root, "notify"), problems)
}

func validateSource(source *Source, line int, problems *[]string) {
	switch source.Type {
	case "file", "directory", "sqlite", "volume":
		if strings.TrimSpace(source.Path) == "" {
			*problems = append(*problems, fmt.Sprintf("line %d: source %q requires path", line, source.Name))
		}
		if source.URLFile != "" || source.URLEnv != "" {
			*problems = append(*problems, fmt.Sprintf("line %d: source %q cannot set a database URL", line, source.Name))
		}
	case "postgres":
		if source.Path != "" {
			*problems = append(*problems, fmt.Sprintf("line %d: postgres source %q uses url_file or url_env, not path", line, source.Name))
		}
		validateSecretReference(source.URLFile, source.URLEnv, "postgres source url", line, true, problems)
	case "":
		*problems = append(*problems, fmt.Sprintf("line %d: source %q requires type", line, source.Name))
	default:
		*problems = append(*problems, fmt.Sprintf("line %d: source %q has unsupported type %q", line, source.Name, source.Type))
	}
	if source.Type == "sqlite" || source.Type == "postgres" {
		if len(source.Exclude) != 0 {
			*problems = append(*problems, fmt.Sprintf("line %d: source %q cannot set file excludes", line, source.Name))
		}
	}
	for _, command := range [][]string{source.Before, source.After} {
		if len(command) > 0 && strings.TrimSpace(command[0]) == "" {
			*problems = append(*problems, fmt.Sprintf("line %d: source %q hook command cannot be empty", line, source.Name))
		}
	}
	if source.Verify != nil {
		verify := source.Verify
		if source.Type != "postgres" && (verify.ScratchURLFile != "" || verify.ScratchURLEnv != "") {
			*problems = append(*problems, fmt.Sprintf("line %d: scratch database settings require a postgres source", line))
		}
		validateSecretReference(verify.ScratchURLFile, verify.ScratchURLEnv, "scratch URL", line, false, problems)
		for _, query := range verify.Queries {
			if strings.TrimSpace(query.Name) == "" || strings.TrimSpace(query.SQL) == "" || query.MinRows < 1 {
				*problems = append(*problems, fmt.Sprintf("line %d: verification queries require name, sql and a positive min_rows", line))
				break
			}
		}
	}
}

func validateSecretReference(file, env, label string, line int, required bool, problems *[]string) {
	if file != "" && env != "" {
		*problems = append(*problems, fmt.Sprintf("line %d: set only one %s file or environment reference", line, label))
		return
	}
	if file == "" && env == "" {
		if required {
			*problems = append(*problems, fmt.Sprintf("line %d: %s must come from a file or environment variable", line, label))
		}
		return
	}
	if env != "" && !envNameRE.MatchString(env) {
		*problems = append(*problems, fmt.Sprintf("line %d: %s environment reference must be a variable name", line, label))
	}
	if file != "" {
		validateSecretFile(file, label, line, problems)
	}
}

func validateSecretFile(path, label string, line int, problems *[]string) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		*problems = append(*problems, fmt.Sprintf("line %d: %s references a missing or unreadable file", line, label))
		return
	}
	file, err := os.Open(path)
	if err != nil {
		*problems = append(*problems, fmt.Sprintf("line %d: %s references a missing or unreadable file", line, label))
		return
	}
	_ = file.Close()
}

func validateObjectLock(lock *ObjectLock, root *yaml.Node, problems *[]string) {
	line := childLine(root, "repository")
	if cfg := mappingChild(root, "repository"); cfg != nil {
		line = childLine(cfg, "object_lock")
	}
	if lock.Mode != "governance" && lock.Mode != "compliance" {
		*problems = append(*problems, fmt.Sprintf("line %d: object_lock.mode must be governance or compliance", line))
	}
	period, err := parsePeriod(lock.Period)
	if err != nil {
		*problems = append(*problems, fmt.Sprintf("line %d: object_lock.period must be a positive duration such as 30d", line))
	} else if period < 48*time.Hour {
		*problems = append(*problems, fmt.Sprintf("line %d: object_lock.period must exceed Kopia's 24-hour maintenance interval by at least one day", line))
	}
}

func validateInterval(value, field string, line int, problems *[]string) {
	duration, err := parsePeriod(value)
	if err != nil || duration <= 0 {
		*problems = append(*problems, fmt.Sprintf("line %d: %s must be daily, weekly, monthly, or a positive duration", line, field))
	}
}

func parsePeriod(value string) (time.Duration, error) {
	switch value {
	case "daily":
		return 24 * time.Hour, nil
	case "weekly":
		return 7 * 24 * time.Hour, nil
	case "monthly":
		return 30 * 24 * time.Hour, nil
	}
	if strings.HasSuffix(value, "d") {
		duration, err := time.ParseDuration(strings.TrimSuffix(value, "d") + "h")
		return duration * 24, err
	}
	if strings.HasSuffix(value, "w") {
		duration, err := time.ParseDuration(strings.TrimSuffix(value, "w") + "h")
		return duration * 7 * 24, err
	}
	return time.ParseDuration(value)
}

func validateNotify(notify *Notify, line int, problems *[]string) {
	validateSecretReference(notify.WebhookURLFile, notify.WebhookURLEnv, "webhook URL", line, false, problems)
	validateSecretReference(notify.PingURLFile, notify.PingURLEnv, "ping URL", line, false, problems)
}

func childLine(root *yaml.Node, key string) int {
	if child := mappingChild(root, key); child != nil {
		return child.Line
	}
	return root.Line
}

func mappingChild(root *yaml.Node, key string) *yaml.Node {
	if root.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == key {
			return root.Content[i+1]
		}
	}
	return nil
}

func sourceLine(root *yaml.Node, index int) int {
	list := mappingChild(root, "sources")
	if list != nil && list.Kind == yaml.SequenceNode && index < len(list.Content) {
		return list.Content[index].Line
	}
	return root.Line
}
