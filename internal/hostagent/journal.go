package hostagent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/dev-gopi/mycloud/internal/modules/provisioning/contract"
)

type journalRecord struct {
	RequestHash        string    `json:"request_hash"`
	JobID              string    `json:"job_id"`
	Operation          string    `json:"operation"`
	ResourceID         string    `json:"resource_id"`
	ExternalResourceID string    `json:"external_resource_id,omitempty"`
	CompletedAt        time.Time `json:"completed_at"`
}

type jobLock struct {
	mu   sync.Mutex
	refs int
}

type Journal struct {
	dir     string
	locksMu sync.Mutex
	locks   map[string]*jobLock
}

func NewJournal(dir string) (*Journal, error) {
	if dir == "" || !filepath.IsAbs(dir) {
		return nil, fmt.Errorf("host agent journal directory must be an absolute path")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("create host agent journal directory: %w", err)
	}
	if err := os.Chmod(dir, 0700); err != nil {
		return nil, fmt.Errorf("secure host agent journal directory: %w", err)
	}
	return &Journal{dir: dir, locks: make(map[string]*jobLock)}, nil
}

func (j *Journal) Execute(ctx context.Context, job contract.Job, operation func(context.Context) (contract.Result, error)) (contract.Result, error) {
	if j == nil || operation == nil {
		return contract.Result{}, ErrNotConfigured
	}
	jobLock := j.acquire(job.ID)
	defer j.release(job.ID, jobLock)

	encodedJob, err := json.Marshal(job)
	if err != nil {
		return contract.Result{}, fmt.Errorf("encode host agent idempotency request: %w", err)
	}
	digest := sha256.Sum256(encodedJob)
	requestHash := hex.EncodeToString(digest[:])
	path := filepath.Join(j.dir, job.ID+".json")
	record, found, err := j.load(path)
	if err != nil {
		return contract.Result{}, err
	}
	if found {
		if record.JobID != job.ID || record.Operation != job.Operation || record.ResourceID != job.ResourceID || record.RequestHash != requestHash {
			return contract.Result{}, contract.PermanentError{Err: errors.New("host agent idempotency key was reused for a different request")}
		}
		return contract.Result{ExternalResourceID: record.ExternalResourceID}, nil
	}
	result, err := operation(ctx)
	if err != nil {
		return contract.Result{}, err
	}
	record = journalRecord{RequestHash: requestHash, JobID: job.ID, Operation: job.Operation, ResourceID: job.ResourceID, ExternalResourceID: result.ExternalResourceID, CompletedAt: time.Now().UTC()}
	if err := j.save(path, record); err != nil {
		return contract.Result{}, fmt.Errorf("persist host agent idempotency journal: %w", err)
	}
	return result, nil
}

func (j *Journal) acquire(jobID string) *jobLock {
	j.locksMu.Lock()
	defer j.locksMu.Unlock()
	entry := j.locks[jobID]
	if entry == nil {
		entry = &jobLock{}
		j.locks[jobID] = entry
	}
	entry.refs++
	entry.mu.Lock()
	return entry
}

func (j *Journal) release(jobID string, entry *jobLock) {
	entry.mu.Unlock()
	j.locksMu.Lock()
	defer j.locksMu.Unlock()
	entry.refs--
	if entry.refs == 0 {
		delete(j.locks, jobID)
	}
}

func (j *Journal) load(path string) (journalRecord, bool, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return journalRecord{}, false, nil
	}
	if err != nil {
		return journalRecord{}, false, fmt.Errorf("read host agent journal: %w", err)
	}
	var record journalRecord
	if err := json.Unmarshal(data, &record); err != nil || record.JobID == "" || record.ResourceID == "" || record.Operation == "" || record.RequestHash == "" {
		return journalRecord{}, false, fmt.Errorf("host agent journal record is corrupt: %s", filepath.Base(path))
	}
	return record, true, nil
}

func (j *Journal) save(path string, record journalRecord) error {
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(j.dir, ".operation-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	dir, err := os.Open(j.dir)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
