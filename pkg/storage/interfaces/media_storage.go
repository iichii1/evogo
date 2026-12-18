package storage_interfaces

import (
	"context"
	"github.com/google/uuid"
)

// MediaScope is issued by the connected client, never read from an event.
type MediaScope struct {
	InstanceID string
	SessionID  uuid.UUID
}

// MediaStorage defines the contract for storing and retrieving media files
type MediaStorage interface {
	// Store saves the media data and returns a temporary signed URL to access it
	Store(ctx context.Context, scope MediaScope, data []byte, fileName string, contentType string) (string, error)

	// Delete removes the stored media
	Delete(ctx context.Context, scope MediaScope, fileName string) error

	// GetURL returns a fresh signed URL for accessing the media
	GetURL(ctx context.Context, scope MediaScope, fileName string) (string, error)
}
