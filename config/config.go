package config

import (
	"os"
	"strconv"

	"go.uber.org/fx"
)

type Config struct {
	AccessToken            string
	Port                   string
	StackLocation          string
	SecretsLocation        string
	APILogEnabled          bool
	APILogFilePath         string
	APILogSizeLimitMB      int
	AuditLogEnabled        bool
	AuditLogFilePath       string
	AuditLogSizeLimitMB    int
	LogLevel               string
	VulnscanPersistenceDir string
	GrypeScannerURL        string
	GrypeScannerToken      string
	BackupLocation         string
	BackupHelperImage      string
	BackupPersistenceDir   string
	MaxSignedBodyBytes     int64
	MaxDownloadBytes       int64
	MaxUploadBytes         int64
	MaxScale               int
	MaxExtractBytes        int64
	ComposeGrantsDir       string
	ComposeGrantTypes      string
}

func NewConfig() *Config {
	return &Config{
		AccessToken:            getEnv("ACCESS_TOKEN", ""),
		Port:                   getEnv("PORT", "8080"),
		StackLocation:          getEnv("STACK_LOCATION", "/opt/compose"),
		SecretsLocation:        getEnv("SECRETS_LOCATION", "/var/lib/berth/secrets"),
		APILogEnabled:          getEnvBool("API_LOG_ENABLED", false),
		APILogFilePath:         getEnv("API_LOG_FILE_PATH", "/var/log/berth-agent/api.jsonl"),
		APILogSizeLimitMB:      getEnvInt("API_LOG_SIZE_LIMIT_MB", 100),
		AuditLogEnabled:        getEnvBool("AUDIT_LOG_ENABLED", false),
		AuditLogFilePath:       getEnv("AUDIT_LOG_FILE_PATH", "/var/log/berth-agent/audit.jsonl"),
		AuditLogSizeLimitMB:    getEnvInt("AUDIT_LOG_SIZE_LIMIT_MB", 100),
		LogLevel:               getEnv("LOG_LEVEL", "info"),
		VulnscanPersistenceDir: getEnv("VULNSCAN_PERSISTENCE_DIR", "/var/lib/berth-agent/scans"),
		GrypeScannerURL:        getEnv("GRYPE_SCANNER_URL", ""),
		GrypeScannerToken:      getEnv("GRYPE_SCANNER_TOKEN", ""),
		BackupLocation:         getEnv("BACKUP_LOCATION", ""),
		BackupHelperImage:      getEnv("BACKUP_HELPER_IMAGE", ""),
		MaxSignedBodyBytes:     int64(getEnvInt("MAX_SIGNED_BODY_MB", 128)) * 1024 * 1024,
		MaxDownloadBytes:       int64(getEnvInt("MAX_DOWNLOAD_MB", 100)) * 1024 * 1024,
		MaxUploadBytes:         int64(getEnvInt("MAX_UPLOAD_MB", 100)) * 1024 * 1024,
		MaxScale:               getEnvInt("MAX_SCALE", 20),
		MaxExtractBytes:        int64(getEnvInt("MAX_EXTRACT_MB", 2048)) * 1024 * 1024,
		BackupPersistenceDir:   getEnv("BACKUP_PERSISTENCE_DIR", "/var/lib/berth-agent/backups"),
		ComposeGrantsDir:       getEnv("COMPOSE_GRANTS_DIR", "/var/lib/berth-agent/grants"),
		ComposeGrantTypes:      getEnv("COMPOSE_GRANT_TYPES", "networks,volumes,container_names,external_links,capabilities,devices,host_paths,host_namespaces,docker_socket,privileged,build"),
	}
}

func (c *Config) GetAPILogEnabled() bool {
	return c.APILogEnabled
}

func (c *Config) GetAPILogFilePath() string {
	return c.APILogFilePath
}

func (c *Config) GetAPILogSizeLimitMB() int {
	return c.APILogSizeLimitMB
}

func getEnv(key, defaultValue string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return defaultValue
}

func getEnvBool(key string, defaultValue bool) bool {
	if value := os.Getenv(key); value != "" {
		if b, err := strconv.ParseBool(value); err == nil {
			return b
		}
	}
	return defaultValue
}

func getEnvInt(key string, defaultValue int) int {
	if value := os.Getenv(key); value != "" {
		if i, err := strconv.Atoi(value); err == nil {
			return i
		}
	}
	return defaultValue
}

var Module = fx.Options(
	fx.Provide(NewConfig),
)
