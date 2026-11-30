package fabric

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"

	mobyclient "github.com/moby/moby/client"
)

const localArchiveDirectory = ".workspace-archives"

var ErrLocalArchiveDownload = errors.New("local_archive_has_no_download_endpoint")

func (p *LocalDockerProvider) LocalWorkspacePodsAbsent(ctx context.Context, account, workspace string, stop bool) (bool, error) {
	if account == "" || workspace == "" {
		return false, ErrLaunchStageBindingConflict
	}
	run := func() (bool, error) {
		labels := localDockerLabels(account, workspace, "", "", "")
		filters := make(mobyclient.Filters)
		for _, key := range []string{"opl.account.id", "opl.workspace.id"} {
			filters = filters.Add("label", key+"="+labels[key])
		}
		items, err := p.docker.ContainerList(ctx, mobyclient.ContainerListOptions{All: true, Filters: filters})
		if err != nil {
			return false, err
		}
		for _, item := range items {
			if item.ID == "" || item.Labels["opl.account.id"] != labels["opl.account.id"] ||
				item.Labels["opl.workspace.id"] != labels["opl.workspace.id"] {
				return false, ErrLaunchStageBindingConflict
			}
			switch string(item.State) {
			case "exited", "created", "dead":
				continue
			}
			if !stop {
				return false, nil
			}
			if err := p.docker.ContainerStop(ctx, item.ID, mobyclient.ContainerStopOptions{}); err != nil {
				return false, err
			}
		}
		return true, nil
	}
	absent, err := run()
	if err != nil || !stop {
		return absent, err
	}
	return p.LocalWorkspacePodsAbsent(ctx, account, workspace, false)
}

func (p *LocalDockerProvider) ArchiveLocalVolume(ctx context.Context, tenant, action string, volume StorageVolume) (ArchiveFact, error) {
	absent, err := p.LocalWorkspacePodsAbsent(ctx, volume.AccountID, volume.WorkspaceID, false)
	if err != nil || !absent {
		return ArchiveFact{}, firstNonNil(err, ErrServerlessPending)
	}
	key, err := WorkspaceArchiveKey("", tenant, volume.WorkspaceID, action, ".tar.gz")
	if err != nil {
		return ArchiveFact{}, err
	}
	root, err := p.openStorageRoot()
	if err != nil {
		return ArchiveFact{}, err
	}
	defer root.Close()
	name := localArchiveDirectory + "/" + key
	if err = root.MkdirAll(filepath.Dir(name), 0700); err != nil {
		return ArchiveFact{}, err
	}
	fact, err := readLocalArchiveManifest(root, name, key)
	if errors.Is(err, os.ErrNotExist) {
		// An archive without its published checksum is only an interrupted
		// attempt. Rebuild it while the original directory is still intact.
		paths, readErr := p.readStorageDirectories(volume)
		if readErr != nil {
			return ArchiveFact{}, readErr
		}
		fact, err = writeLocalArchive(ctx, root, name, key, paths.Workspace)
	}
	if err != nil {
		return ArchiveFact{}, err
	}
	if err = p.verifyLocalArchive(root, name, fact); err != nil {
		return ArchiveFact{}, err
	}
	if _, err = p.DestroyStorageVolume(ctx, volume); err != nil {
		return ArchiveFact{}, err
	}
	return fact, nil
}

func writeLocalArchive(ctx context.Context, root *os.Root, name, key, source string) (ArchiveFact, error) {
	temp := name + ".tmp"
	f, err := root.OpenFile(temp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return ArchiveFact{}, err
	}
	defer root.Remove(temp)
	hash := sha256.New()
	tar := exec.CommandContext(ctx, "tar", "-czf", "-", "-C", source, "data", "projects")
	tar.Stdout = io.MultiWriter(f, hash)
	if err = tar.Run(); err != nil {
		f.Close()
		return ArchiveFact{}, err
	}
	info, err := f.Stat()
	err = errors.Join(err, f.Sync(), f.Close())
	if err != nil {
		return ArchiveFact{}, err
	}
	if err = root.Rename(temp, name); err != nil {
		return ArchiveFact{}, err
	}
	fact := ArchiveFact{Key: key, SHA256: hex.EncodeToString(hash.Sum(nil)), SizeBytes: info.Size()}
	if read, err := readLocalArchiveFact(root, name, key); err != nil || read != fact {
		return ArchiveFact{}, firstNonNil(err, ErrArchiveIntegrity)
	}
	if err := persistLocalArchiveManifest(root, name, fact); err != nil {
		return ArchiveFact{}, err
	}
	dir, err := root.Open(filepath.Dir(name))
	if err != nil {
		return ArchiveFact{}, err
	}
	if err = errors.Join(dir.Sync(), dir.Close()); err != nil {
		return ArchiveFact{}, err
	}
	return fact, nil
}

func persistLocalArchiveManifest(root *os.Root, name string, fact ArchiveFact) error {
	temp := name + ".json.tmp"
	file, err := root.OpenFile(temp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(temp)
	if err = errors.Join(json.NewEncoder(file).Encode(fact), file.Sync(), file.Close()); err != nil {
		return err
	}
	return root.Rename(temp, name+".json")
}

func readLocalArchiveManifest(root *os.Root, name, key string) (ArchiveFact, error) {
	file, err := root.Open(name + ".json")
	if err != nil {
		return ArchiveFact{}, err
	}
	defer file.Close()
	var fact ArchiveFact
	if err = json.NewDecoder(io.LimitReader(file, 4096)).Decode(&fact); err != nil || !fact.Valid() || fact.Key != key {
		return ArchiveFact{}, ErrArchiveIntegrity
	}
	return fact, nil
}

func readLocalArchiveFact(root *os.Root, name, key string) (ArchiveFact, error) {
	if info, err := root.Lstat(name); err != nil || !info.Mode().IsRegular() {
		return ArchiveFact{}, firstNonNil(err, ErrArchiveIntegrity)
	}
	file, err := root.Open(name)
	if err != nil {
		return ArchiveFact{}, err
	}
	defer file.Close()
	hash := sha256.New()
	size, err := io.Copy(hash, file)
	if err != nil {
		return ArchiveFact{}, err
	}
	return ArchiveFact{Key: key, SHA256: hex.EncodeToString(hash.Sum(nil)), SizeBytes: size}, nil
}

func (*LocalDockerProvider) verifyLocalArchive(root *os.Root, name string, fact ArchiveFact) error {
	if !fact.Valid() {
		return ErrArchiveIntegrity
	}
	read, err := readLocalArchiveFact(root, name, fact.Key)
	if err != nil || read != fact {
		return firstNonNil(err, ErrArchiveIntegrity)
	}
	return nil
}

func (p *LocalDockerProvider) RestoreLocalVolume(ctx context.Context, tenant string, volume StorageVolume, fact ArchiveFact) (StorageVolume, error) {
	if ValidateWorkspaceArchiveKey("", tenant, volume.WorkspaceID, fact.Key, ".tar.gz") != nil {
		return StorageVolume{}, ErrArchiveIntegrity
	}
	absent, err := p.LocalWorkspacePodsAbsent(ctx, volume.AccountID, volume.WorkspaceID, false)
	if err != nil || !absent {
		return StorageVolume{}, firstNonNil(err, ErrServerlessPending)
	}
	root, err := p.openStorageRoot()
	if err != nil {
		return StorageVolume{}, err
	}
	defer root.Close()
	name := localArchiveDirectory + "/" + fact.Key
	if err = p.verifyLocalArchive(root, name, fact); err != nil {
		return StorageVolume{}, err
	}
	paths, err := p.ensureStorageDirectories(ctx, localDockerStorageMetadata{
		SchemaVersion: localDockerStorageMetadataSchemaVersion, StorageID: volume.ID, AccountID: volume.AccountID, WorkspaceID: volume.WorkspaceID, SizeGB: volume.SizeGB,
	}, volume.SizeGB)
	if err != nil {
		return StorageVolume{}, err
	}
	file, err := root.Open(name)
	if err != nil {
		return StorageVolume{}, err
	}
	defer file.Close()
	tar := exec.CommandContext(ctx, "tar", "-xzf", "-", "-C", paths.Workspace)
	tar.Stdin = file
	if err = tar.Run(); err != nil {
		return StorageVolume{}, err
	}
	return p.ReadStorageVolume(ctx, volume)
}

func (p *LocalDockerProvider) DeleteLocalArchives(tenant, workspace string, facts []ArchiveFact) error {
	root, err := p.openStorageRoot()
	if err != nil {
		return err
	}
	defer root.Close()
	for _, fact := range facts {
		if ValidateWorkspaceArchiveKey("", tenant, workspace, fact.Key, ".tar.gz") != nil {
			return ErrArchiveIntegrity
		}
		name := localArchiveDirectory + "/" + fact.Key
		if err = p.verifyLocalArchive(root, name, fact); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		for _, path := range []string{name, name + ".json"} {
			if err = root.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}
