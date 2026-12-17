package serverconfig

import (
	"context"
	"maps"
	"slices"
	"strings"

	"emperror.dev/errors"

	sparkhistorytool "github.com/webcenter-fr/eino-ext/components/tool/sparkhistory"
	sparkhistoryclient "github.com/webcenter-fr/eino-ext/libs/sparkhistory"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/validate"

	"github.com/webcenter-fr/go-mcp-platform/internal/secretref"
)

// Spark History Server defaults. Zero means "apply the default", matching the
// eino-ext component.
const (
	DefaultSparkHistoryTimeout          = DefaultTimeout
	DefaultSparkHistoryMaxResponseBytes = int64(16 << 20)
	DefaultSparkHistoryMaxPlanChars     = 200_000
	DefaultSparkHistoryMaxTextChars     = 4_000
	DefaultSparkHistoryMaxSQLNodes      = 500
)

// Platform header policy. The eino-ext client also caps the count and checks
// HTTP validity; these bounds additionally cap secret-backed values.
const (
	maxSparkHistoryHeaders          = 32
	maxSparkHistoryHeaderValueBytes = 4096
	maxSparkHistoryHeaderBytes      = 16384
)

// forbiddenSparkHistoryHeader is the only header an operator must not fix: the
// Authorization header carries the credentials the platform owns.
const forbiddenSparkHistoryHeader = "authorization"

// applySparkHistoryDefaults fills the family defaults so the loaded
// configuration is validated against the same effective values the tools use.
func applySparkHistoryDefaults(family *SparkHistoryFamily) {
	if family == nil {
		return
	}
	for name, entry := range family.Instances {
		if entry.Timeout == "" {
			entry.Timeout = DefaultSparkHistoryTimeout
		}
		if entry.MaxResponseBytes == 0 {
			entry.MaxResponseBytes = DefaultSparkHistoryMaxResponseBytes
		}
		if entry.MaxPlanCharacters == 0 {
			entry.MaxPlanCharacters = DefaultSparkHistoryMaxPlanChars
		}
		if entry.MaxTextCharacters == 0 {
			entry.MaxTextCharacters = DefaultSparkHistoryMaxTextChars
		}
		if entry.MaxSQLNodes == 0 {
			entry.MaxSQLNodes = DefaultSparkHistoryMaxSQLNodes
		}
		family.Instances[name] = entry
	}
}

// resolveSparkHistorySecrets resolves every Spark History Server secret
// reference. File wins over environment; a configured reference that resolves
// empty is an error so a typo cannot silently downgrade to anonymous access.
func resolveSparkHistorySecrets(family *SparkHistoryFamily) error {
	if family == nil {
		return nil
	}
	for _, name := range slices.Sorted(maps.Keys(family.Instances)) {
		entry := family.Instances[name]
		label := "sparkhistory instance " + name

		var err error
		if entry.Username, err = resolveSparkHistorySecret(entry.UsernameFile, entry.UsernameEnv, label+" username"); err != nil {
			return err
		}
		if entry.Password, err = resolveSparkHistorySecret(entry.PasswordFile, entry.PasswordEnv, label+" password"); err != nil {
			return err
		}
		if entry.BearerToken, err = resolveSparkHistorySecret(entry.TokenFile, entry.TokenEnv, label+" token"); err != nil {
			return err
		}

		for _, headerName := range slices.Sorted(maps.Keys(entry.Headers)) {
			header := entry.Headers[headerName]
			value, err := resolveSparkHistorySecret(header.ValueFile, header.ValueEnv,
				label+" header "+headerName+" value")
			if err != nil {
				return err
			}
			header.Value = value
			entry.Headers[headerName] = header
		}
		family.Instances[name] = entry
	}
	return nil
}

// resolveSparkHistorySecret resolves one secret reference and rejects a
// configured reference that resolves to an empty value.
func resolveSparkHistorySecret(file, env, name string) (string, error) {
	value, err := secretref.Resolve(file, env, "", name)
	if err != nil {
		return "", err
	}
	if value == "" && (file != "" || env != "") {
		return "", errors.Errorf("%s reference resolved to an empty value; set the referenced secret or remove the reference", name)
	}
	return value, nil
}

// validateSparkHistoryFamily validates a Spark History Server family. It is
// called from Load and again from Build, so direct programmatic callers get
// the same checks. No request is made to any SHS.
func validateSparkHistoryFamily(ctx context.Context, family *SparkHistoryFamily) error {
	if family == nil || len(family.Instances) == 0 {
		return errors.New("serverconfig: sparkhistory family requires at least one instance")
	}

	names := slices.Sorted(maps.Keys(family.Instances))
	for _, name := range names {
		if err := validateSparkHistoryInstanceName(name); err != nil {
			return err
		}
	}

	// The secret invariants run before struct validation so a configured but
	// unresolved reference reports "empty value" rather than a generic
	// required-field error.
	for _, name := range names {
		if err := validateSparkHistoryInstanceSecrets(name, family.Instances[name]); err != nil {
			return err
		}
	}

	if err := validate.Struct(family); err != nil {
		return errors.Wrap(err, "serverconfig: invalid sparkhistory family configuration")
	}

	configs := sparkHistoryConfigsFromFamily(family)
	for _, name := range names {
		config := configs[name]
		if err := validate.Struct(&config); err != nil {
			return errors.Wrapf(err, "serverconfig: invalid sparkhistory instance %q", name)
		}
		// NewClient validates the URL, timeout, response cap and headers with
		// the real component rules. It performs no network call.
		if _, err := sparkhistoryclient.NewClient(ctx, config.Config); err != nil {
			return errors.Wrapf(err, "serverconfig: invalid sparkhistory instance %q", name)
		}
	}
	return nil
}

// validateSparkHistoryInstanceName rejects names that would be ambiguous in a
// tool argument or a Secret key.
func validateSparkHistoryInstanceName(name string) error {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return errors.New("serverconfig: sparkhistory instance name must not be empty or whitespace")
	}
	if trimmed != name {
		return errors.Errorf("serverconfig: sparkhistory instance name %q must not have leading or trailing whitespace", name)
	}
	if len(name) > 128 {
		return errors.Errorf("serverconfig: sparkhistory instance name %q exceeds 128 characters", name)
	}
	return nil
}

// validateSparkHistoryInstanceSecrets rechecks the secret invariants so a
// direct Build caller is not trusted to have run Load. Secrets are never
// included in an error message.
func validateSparkHistoryInstanceSecrets(name string, entry SparkHistoryInstanceEntry) error {
	// Basic auth is all-or-nothing, even when a bearer token is also set.
	usernameSet := entry.UsernameFile != "" || entry.UsernameEnv != "" || entry.Username != ""
	passwordSet := entry.PasswordFile != "" || entry.PasswordEnv != "" || entry.Password != ""
	if usernameSet != passwordSet {
		return errors.Errorf("serverconfig: sparkhistory instance %q must configure both Basic auth username and password, or neither", name)
	}

	for _, secret := range []struct{ kind, file, env, value string }{
		{"username", entry.UsernameFile, entry.UsernameEnv, entry.Username},
		{"password", entry.PasswordFile, entry.PasswordEnv, entry.Password},
		{"token", entry.TokenFile, entry.TokenEnv, entry.BearerToken},
	} {
		if err := validateSparkHistoryResolvedSecret(name, secret.kind, secret.file, secret.env, secret.value); err != nil {
			return err
		}
		if strings.ContainsAny(secret.value, "\r\n") {
			return errors.Errorf("serverconfig: sparkhistory instance %q %s contains a line break", name, secret.kind)
		}
	}

	count := 0
	aggregate := 0
	seen := make(map[string]string, len(entry.Headers))
	for _, headerName := range slices.Sorted(maps.Keys(entry.Headers)) {
		count++
		header := entry.Headers[headerName]
		if err := validateSparkHistoryResolvedSecret(name, "header "+headerName+" value", header.ValueFile, header.ValueEnv, header.Value); err != nil {
			return err
		}
		if strings.ContainsAny(header.Value, "\r\n") {
			return errors.Errorf("serverconfig: sparkhistory instance %q header %q contains a line break", name, headerName)
		}
		lower := strings.ToLower(headerName)
		if lower == forbiddenSparkHistoryHeader {
			return errors.Errorf("serverconfig: sparkhistory instance %q must not configure the %s header; use tokenFile/tokenEnv or Basic auth", name, headerName)
		}
		if previous, duplicate := seen[lower]; duplicate {
			return errors.Errorf("serverconfig: sparkhistory instance %q configures header %q more than once (also %q)", name, headerName, previous)
		}
		seen[lower] = headerName
		if len(header.Value) > maxSparkHistoryHeaderValueBytes {
			return errors.Errorf("serverconfig: sparkhistory instance %q header %q value exceeds %d bytes", name, headerName, maxSparkHistoryHeaderValueBytes)
		}
		aggregate += len(headerName) + len(header.Value)
	}
	if count > maxSparkHistoryHeaders {
		return errors.Errorf("serverconfig: sparkhistory instance %q configures %d headers; at most %d are allowed", name, count, maxSparkHistoryHeaders)
	}
	if aggregate > maxSparkHistoryHeaderBytes {
		return errors.Errorf("serverconfig: sparkhistory instance %q headers exceed %d combined name and value bytes", name, maxSparkHistoryHeaderBytes)
	}
	return nil
}

// validateSparkHistoryResolvedSecret rejects a configured reference whose
// resolved value is empty. The value itself is never included.
func validateSparkHistoryResolvedSecret(instance, kind, file, env, value string) error {
	if (file != "" || env != "") && value == "" {
		return errors.Errorf("serverconfig: sparkhistory instance %q %s reference is configured but resolves to an empty value", instance, kind)
	}
	return nil
}

// sparkHistoryConfigsFromFamily converts the secret-reference configuration to
// the eino-ext component configuration. The input is never mutated.
func sparkHistoryConfigsFromFamily(family *SparkHistoryFamily) sparkhistorytool.Configs {
	configs := make(sparkhistorytool.Configs, len(family.Instances))
	for name, entry := range family.Instances {
		var headers map[string]string
		if len(entry.Headers) > 0 {
			headers = make(map[string]string, len(entry.Headers))
			for headerName, header := range entry.Headers {
				headers[headerName] = header.Value
			}
		}
		configs[name] = sparkhistorytool.Config{
			Config: sparkhistoryclient.Config{
				URL:              entry.URL,
				Username:         entry.Username,
				Password:         entry.Password,
				BearerToken:      entry.BearerToken,
				Headers:          headers,
				TLSSkipVerify:    entry.TLSSkipVerify,
				Timeout:          entry.Timeout,
				MaxResponseBytes: entry.MaxResponseBytes,
			},
			MaxPlanCharacters: entry.MaxPlanCharacters,
			MaxTextCharacters: entry.MaxTextCharacters,
			MaxSQLNodes:       entry.MaxSQLNodes,
		}
	}
	return configs
}
