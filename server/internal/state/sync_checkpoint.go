package state

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"yobo/server/internal/platform"
)

const (
	syncCheckpointFile        = "host-watermark"
	pendingSyncCheckpointFile = "host-watermark-pending"
	eventIDAt                 = `SELECT json_extract(body, '$.event_id') FROM events WHERE seq=?`
)

type checkpointDirectory struct {
	Location   string
	Device     uint64
	Inode      uint64
	VolumeUUID string `json:",omitempty"`
}

// A remounted macOS volume can have a different st_dev. Only replace the
// device check when the saved checkpoint already identifies the volume.
func (saved checkpointDirectory) matches(current checkpointDirectory) bool {
	if saved.Location != current.Location || saved.Inode != current.Inode {
		return false
	}
	if saved.VolumeUUID != "" {
		return saved.VolumeUUID == current.VolumeUUID
	}
	return saved.Device == current.Device
}

type syncCheckpoint struct {
	checkpointDirectory
	Environment     string
	Sequence        int64
	EventID         string                    `json:",omitempty"`
	DataEpoch       string                    `json:",omitempty"`
	RelayEpoch      string                    `json:",omitempty"`
	Retirements     []SyncRelayRetirement     `json:",omitempty"`
	MigrationOwners map[string]MigrationOwner `json:",omitempty"`
}

// Capture the directory once under the service lock. All commits made by
// this store belong to that directory, even if the path is later replaced.
func identifyDirectory(dir string) (checkpointDirectory, error) {
	location, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return checkpointDirectory{}, err
	}
	location, err = filepath.Abs(location)
	if err != nil {
		return checkpointDirectory{}, err
	}
	device, inode, err := platform.DirectoryID(location)
	if err != nil {
		return checkpointDirectory{}, err
	}
	volume, err := volumeUUID(location)
	return checkpointDirectory{Location: location, Device: device, Inode: inode, VolumeUUID: volume}, err
}

func readSyncCheckpoint(path string) (out syncCheckpoint, err error) {
	body, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err == nil {
		err = json.Unmarshal(body, &out)
	}
	return out, err
}

func (s *Store) syncCheckpointForStartup(recoveryID string) (syncCheckpoint, string, error) {
	confirmed, err := readSyncCheckpoint(filepath.Join(s.directory.Location, syncCheckpointFile))
	if err != nil {
		return syncCheckpoint{}, "", err
	}
	pending, err := readSyncCheckpoint(filepath.Join(s.directory.Location, pendingSyncCheckpointFile))
	if err != nil {
		return syncCheckpoint{}, "", err
	}
	if s.sequence == 0 || confirmed.EventID == "" && pending.EventID == "" {
		return confirmed, "", nil
	}
	var eventID sql.NullString
	if err := s.db.QueryRow(eventIDAt, s.sequence).Scan(&eventID); err != nil {
		return syncCheckpoint{}, "", err
	}
	if s.pendingCheckpointMatches(confirmed, pending, eventID.String, recoveryID) {
		if err := s.confirmSyncCheckpoint(); err != nil {
			return syncCheckpoint{}, "", err
		}
		confirmed = pending
	}
	return confirmed, eventID.String, nil
}

func (s *Store) pendingCheckpointMatches(confirmed, pending syncCheckpoint, eventID, recoveryID string) bool {
	sync := s.state.Sync
	if pending.EventID == "" || pending.EventID != eventID || pending.Sequence != s.sequence ||
		!pending.matches(s.directory) ||
		pending.Environment != sync.EnvironmentID || pending.DataEpoch != sync.DataEpoch {
		return false
	}
	if recoveryID != "" {
		return sync.RecoveryID == recoveryID
	}
	if confirmed.Sequence == 0 && confirmed.Environment == "" {
		return pending.Sequence == 1
	}
	return pending.Sequence == confirmed.Sequence+1 && confirmed.Location == pending.Location &&
		(confirmed.Inode == 0 || confirmed.matches(pending.checkpointDirectory)) &&
		confirmed.Environment == pending.Environment && (confirmed.DataEpoch == "" || confirmed.DataEpoch == pending.DataEpoch)
}

func (s *Store) stageSyncCheckpoint(sync SyncState, sequence int64, eventID string) error {
	body, err := json.Marshal(syncCheckpoint{
		checkpointDirectory: s.directory, Environment: sync.EnvironmentID, Sequence: sequence,
		EventID: eventID, DataEpoch: sync.DataEpoch,
		RelayEpoch: sync.relayEpoch(), Retirements: sync.RelayRetirements,
		MigrationOwners: sync.MigrationOwners,
	})
	if err != nil {
		return err
	}
	return writePrivateFile(filepath.Join(s.directory.Location, pendingSyncCheckpointFile), body)
}

func (s *Store) confirmSyncCheckpoint() error {
	dir := s.directory.Location
	if err := platform.Rename(filepath.Join(dir, pendingSyncCheckpointFile), filepath.Join(dir, syncCheckpointFile)); err != nil {
		return err
	}
	return syncDirectory(dir)
}

func writePrivateFile(destination string, body []byte) error {
	temp, err := os.CreateTemp(filepath.Dir(destination), ".host-watermark-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	_, err = temp.Write(body)
	if err == nil {
		err = temp.Sync()
	}
	closeErr := temp.Close()
	if err = errors.Join(err, closeErr); err != nil {
		return err
	}
	if err := platform.Rename(temp.Name(), destination); err != nil {
		return err
	}
	return syncDirectory(filepath.Dir(destination))
}

func syncDirectory(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return platform.SyncDirectory(dir)
}
