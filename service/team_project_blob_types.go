package service

import (
	"context"
	"io"
	"time"

	"gorm.io/gorm"
)

const TeamProjectBlobChunkBytes = 4 << 20
const TeamProjectGitInventoryPolicy = "repository-documents-stream/v4"

type TeamProjectBlobSource struct {
	OwnerKey, ProjectID, BindingID                         string
	BindingRevision                                        int64
	Kind, ID, Version, Commit, Path, BlobOID, ObjectFormat string
	Bytes                                                  int64
	ExpectedSHA256                                         string
	Protected                                              bool
}
type TeamProjectBlobIdentity struct {
	ObjectID string
	Source   TeamProjectBlobSource
}
type TeamProjectBlobCodec interface {
	CreateEnvelope(context.Context, TeamProjectBlobIdentity) (string, error)
	EncodeChunk(context.Context, TeamProjectBlobIdentity, string, int64, []byte) ([]byte, error)
	DecodeChunk(context.Context, TeamProjectBlobIdentity, string, int64, []byte) ([]byte, error)
	SealManifest(context.Context, TeamProjectBlobIdentity, string, []byte) ([]byte, error)
	OpenManifest(context.Context, TeamProjectBlobIdentity, string, []byte) ([]byte, error)
	RewrapEnvelope(context.Context, TeamProjectBlobIdentity, string) (string, error)
}
type TeamProjectBlobConfig struct {
	Root                                                             string
	MaxObjectBytes, ProjectQuotaBytes, TotalQuotaBytes, ReserveBytes int64
	LeaseDuration                                                    time.Duration
}
type TeamProjectBlobStore struct {
	db         *gorm.DB
	config     TeamProjectBlobConfig
	codec      TeamProjectBlobCodec
	writeScope *teamBlobWriteScope
}
type TeamProjectBlobReceipt struct {
	ObjectRef, State, Encoding, PlainSHA256   string
	Bytes, ReceivedBytes, NextChunk, Revision int64
	SealedAt                                  int64
}
type TeamProjectBlobChunkManifest struct {
	Index, PlainBytes, StoredBytes int64
	StoredSHA256                   string
}
type TeamProjectBlobManifest struct {
	Schema      string
	Identity    TeamProjectBlobIdentity
	PlainSHA256 string
	Bytes       int64
	Chunks      []TeamProjectBlobChunkManifest
}

// OpenStream accepts already-authorized scope, not a filesystem path. Its
// reader authenticates each complete chunk before exposing any of that chunk.
type TeamProjectBlobReadStream struct {
	io.ReadCloser
	Bytes                 int64
	PlainSHA256, Encoding string
}
type TeamProjectBlobArchiveFile struct {
	Path, SHA256 string
	Bytes        int64
}
type TeamProjectBlobArchive struct {
	ObjectRef, Encoding string
	Files               []TeamProjectBlobArchiveFile
}
type TeamProjectGitInventoryRef struct {
	Ref, Commit, ObservedCommit, ObjectFormat, Policy, TreeDigest string
	RecordCount, PageCount                                        int64
	DiscoveryComplete                                             bool
}
type TeamProjectGitInventoryPageData struct {
	Schema, Policy, InventoryRef, Commit, ParentDigest, PageDigest, TreeDigest string
	Ordinal, Start, Count                                                      int64
	Entries                                                                    []TeamProjectGitDocumentEntry
	NextCursor                                                                 string
	DiscoveryComplete                                                          bool
}
