package minio_storage

import (
	"bytes"
	"context"
	"fmt"
	"github.com/google/uuid"
	"regexp"
	"time"

	storage_interfaces "github.com/evolution-foundation/evolution-go/pkg/storage/interfaces"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

type MinioMediaStorage struct {
	client     *minio.Client
	bucketName string
}

const mediaURLLifetime = 15 * time.Minute

var objectName = regexp.MustCompile(`^[a-f0-9-]{36}\.[a-z0-9]{1,10}$`)

func resolveFilePath(scope storage_interfaces.MediaScope, fileName string) (string, error) {
	instance, err := uuid.Parse(scope.InstanceID)
	if err != nil || instance == uuid.Nil || scope.SessionID == uuid.Nil || !objectName.MatchString(fileName) {
		return "", fmt.Errorf("invalid media scope or name")
	}
	id, err := uuid.Parse(fileName[:36])
	if err != nil || id == uuid.Nil {
		return "", fmt.Errorf("invalid media name")
	}
	return fmt.Sprintf("evolution-go-medias/%s/%s/%s", instance, scope.SessionID, fileName), nil
}

func NewMinioMediaStorage(
	endpoint,
	accessKeyID,
	secretAccessKey,
	bucketName,
	region string,
	useSSL bool,
) (storage_interfaces.MediaStorage, error) {
	client, err := minio.New(endpoint, &minio.Options{
		Creds:  credentials.NewStaticV4(accessKeyID, secretAccessKey, ""),
		Secure: useSSL,
		Region: region,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create MinIO client: %w", err)
	}

	// Bucket policies belong to the operator. This client only needs object access.
	return &MinioMediaStorage{
		client:     client,
		bucketName: bucketName,
	}, nil
}

func (m *MinioMediaStorage) Store(ctx context.Context, scope storage_interfaces.MediaScope, data []byte, fileName string, contentType string) (string, error) {
	filePath, err := resolveFilePath(scope, fileName)
	if err != nil {
		return "", err
	}
	reader := bytes.NewReader(data)

	_, err = m.client.PutObject(ctx, m.bucketName, filePath, reader, int64(len(data)), minio.PutObjectOptions{
		ContentType: contentType,
	})
	if err != nil {
		return "", fmt.Errorf("failed to store object: %w", err)
	}

	return m.signedURL(ctx, filePath)
}

func (m *MinioMediaStorage) signedURL(ctx context.Context, filePath string) (string, error) {
	presignedURL, err := m.client.PresignedGetObject(ctx, m.bucketName, filePath, mediaURLLifetime, nil)
	if err != nil {
		return "", fmt.Errorf("failed to generate presigned URL: %w", err)
	}
	return presignedURL.String(), nil
}

func (m *MinioMediaStorage) Delete(ctx context.Context, scope storage_interfaces.MediaScope, fileName string) error {
	filePath, err := resolveFilePath(scope, fileName)
	if err != nil {
		return fmt.Errorf("failed to resolve file path: %w", err)
	}

	err = m.client.RemoveObject(ctx, m.bucketName, filePath, minio.RemoveObjectOptions{})
	if err != nil {
		return fmt.Errorf("failed to delete object: %w", err)
	}
	return nil
}

func (m *MinioMediaStorage) GetURL(ctx context.Context, scope storage_interfaces.MediaScope, fileName string) (string, error) {
	filePath, err := resolveFilePath(scope, fileName)
	if err != nil {
		return "", fmt.Errorf("failed to resolve file path: %w", err)
	}

	// Check if object exists
	_, err = m.client.StatObject(ctx, m.bucketName, filePath, minio.StatObjectOptions{})
	if err != nil {
		return "", fmt.Errorf("failed to get object stats: %w", err)
	}

	return m.signedURL(ctx, filePath)
}
