package operations

import (
	"time"

	"github.com/tech-arch1tect/berth-agent/internal/backup"
	"github.com/tech-arch1tect/berth-agent/internal/registryauth"
)

type OperationRequest struct {
	Command             string                    `json:"command"`
	Options             []string                  `json:"options"`
	Services            []string                  `json:"services"`
	RegistryCredentials []registryauth.Credential `json:"registry_credentials,omitempty"`
	BackupPassword      string                    `json:"backup_password,omitempty"`
	S3Repository        *backup.S3Repository      `json:"s3_repository,omitempty"`
	TimeoutSeconds      int                       `json:"timeout_seconds,omitempty"`
}

type OperationResponse struct {
	OperationID string `json:"operationId"`
}

type StreamMessage struct {
	Type      string    `json:"type"`
	Data      string    `json:"data"`
	Timestamp time.Time `json:"timestamp"`
}

type StreamMessageType string

const (
	StreamTypeStdout   StreamMessageType = "stdout"
	StreamTypeStderr   StreamMessageType = "stderr"
	StreamTypeProgress StreamMessageType = "progress"
	StreamTypeComplete StreamMessageType = "complete"
	StreamTypeError    StreamMessageType = "error"
)

type CompleteMessage struct {
	Type     StreamMessageType `json:"type"`
	Success  bool              `json:"success"`
	ExitCode int               `json:"exitCode"`
}

type Operation struct {
	ID                string
	StackName         string
	Request           OperationRequest
	StartTime         time.Time
	Status            string
	ExitCode          *int
	IsSelfOp          bool
	Broadcaster       *Broadcaster
	backupReservation backup.OperationReservation
}
