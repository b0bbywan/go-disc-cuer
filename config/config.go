package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/viper"
)

// AppName is the standalone binary's fixed identity.
const AppName = "disc-cuer"

// projectURL is the contact given in the User-Agent.
const projectURL = "https://github.com/b0bbywan/go-disc-cuer"

// AppVersion is the standalone binary's version. It is a var, not a const, so a
// release build can stamp it through the linker:
//
//	go build -ldflags "-X github.com/b0bbywan/go-disc-cuer/config.AppVersion=$(git describe --tags)"
//
// Library consumers do not touch this: they pass their own name and version to
// NewConfig, and that identity is what the GNUDB hello reports. The default
// "dev" placeholder marks an unstamped local build.
var AppVersion = "dev"

// Default HTTP timeouts, used when the matching Config field is zero. Each one
// bounds a single request, response body included, on top of any deadline the
// caller's context carries.
const (
	DefaultHTTPTimeout     = 10 * time.Second // GNUDB and MusicBrainz requests
	DefaultCoverArtTimeout = 30 * time.Second // Cover Art Archive, which redirects to the slower archive.org
)

type Config struct {
	AppName         string
	AppVersion      string
	GnuHelloEmail   string
	GnuDbUrl        string
	CacheLocation   string
	Device          string
	HTTPTimeout     time.Duration // metadata requests; zero means DefaultHTTPTimeout
	CoverArtTimeout time.Duration // cover art download; zero means DefaultCoverArtTimeout
}

// NewDefaultConfig creates a Config struct with default application settings.
// It is useful when no specific customization is required.
//
// Returns:
//   - *Config: A configuration instance with default values.
//   - error: Any error encountered during initialization.
func NewDefaultConfig() (*Config, error) {
	return NewConfig(AppName, AppVersion, "")
}

// NewConfig initializes the Config struct for the specified application with custom settings.
//
// Parameters:
//   - appName: The name of the application. Defaults to the package-level AppName if empty.
//   - appVersion: The version of the application. Defaults to the package-level AppVersion if empty.
//   - baseCacheFolder: The base folder for caching. Uses system defaults if empty.
//
// Returns:
//   - *Config: A configuration instance populated with the given settings.
//   - error: Any error encountered during initialization.
func NewConfig(appName, appVersion, baseCacheFolder string) (*Config, error) {
	if appName == "" {
		appName = AppName
	}
	if appVersion == "" {
		appVersion = AppVersion
	}
	cacheLocation := getCacheFolder(baseCacheFolder, appName)
	viper.SetDefault("cacheLocation", cacheLocation)
	viper.SetDefault("gnuHelloEmail", "")
	viper.SetDefault("gnuDbUrl", "https://gnudb.gnudb.org")
	viper.SetDefault("device", "/dev/sr0")
	viper.SetDefault("httpTimeout", DefaultHTTPTimeout)
	viper.SetDefault("coverArtTimeout", DefaultCoverArtTimeout)

	// Load configuration paths and environment variables
	viper.SetConfigName("config")
	viper.SetConfigType("yaml")
	viper.AddConfigPath(filepath.Join("/etc", appName))
	if home, err := os.UserHomeDir(); err == nil {
		viper.AddConfigPath(filepath.Join(home, ".config", appName))
	}
	viper.SetEnvPrefix(strings.ToUpper(strings.ReplaceAll(appName, "-", "_")))
	viper.AutomaticEnv()

	// Attempt to read configuration file
	if err := viper.ReadInConfig(); err != nil {
		if _, ok := err.(viper.ConfigFileNotFoundError); !ok {
			return nil, fmt.Errorf("error reading config file: %v", err)
		}
	}

	// Populate the Config struct
	config := &Config{
		AppName:         appName,
		AppVersion:      appVersion,
		CacheLocation:   viper.GetString("cacheLocation"),
		GnuHelloEmail:   viper.GetString("gnuHelloEmail"),
		GnuDbUrl:        viper.GetString("gnuDbUrl"),
		Device:          viper.GetString("device"),
		HTTPTimeout:     getTimeout("httpTimeout"),
		CoverArtTimeout: getTimeout("coverArtTimeout"),
	}

	// Validate required fields
	if config.GnuHelloEmail == "" {
		fmt.Fprintf(os.Stderr, "Warning: gnuHelloEmail is required for gnuDB operations.\n")
	}

	return config, nil
}

// GetCacheLocation retrieves the cache folder path for the current configuration.
//
// Returns:
//   - string: The cache folder path.
func (c *Config) GetCacheLocation() string {
	return c.CacheLocation
}

// GetUserAgent returns the User-Agent naming the application, in the format
// MusicBrainz asks for: name/version ( contact ). The contact is this project,
// never GnuHelloEmail, which the user gave for GNUDB only.
func (c *Config) GetUserAgent() string {
	name, version := c.AppName, c.AppVersion
	if name == "" {
		name = AppName
	}
	if version == "" {
		version = AppVersion
	}
	return fmt.Sprintf("%s/%s ( %s )", name, version, projectURL)
}

// GetHTTPTimeout returns the timeout of one GNUDB or MusicBrainz request.
func (c *Config) GetHTTPTimeout() time.Duration {
	return orDefault(c.HTTPTimeout, DefaultHTTPTimeout)
}

// GetCoverArtTimeout returns the timeout of one cover art download.
func (c *Config) GetCoverArtTimeout() time.Duration {
	return orDefault(c.CoverArtTimeout, DefaultCoverArtTimeout)
}

// getTimeout reads a duration such as "30s" or "1m" from viper. A number without
// a unit counts as seconds: viper alone would read it as nanoseconds, and every
// request would time out at once.
func getTimeout(key string) time.Duration {
	if seconds, err := strconv.ParseFloat(viper.GetString(key), 64); err == nil {
		return time.Duration(seconds * float64(time.Second))
	}
	return viper.GetDuration(key)
}

func orDefault(d, def time.Duration) time.Duration {
	if d <= 0 {
		return def
	}
	return d
}

func getCacheFolder(baseCacheFolder, appName string) string {
	if baseCacheFolder == "" {
		return getDefaultCacheFolder(appName)
	}
	return baseCacheFolder
}

func getDefaultCacheFolder(appName string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join("/var", "cache", appName)
	}
	return filepath.Join(home, ".cache", appName)
}
