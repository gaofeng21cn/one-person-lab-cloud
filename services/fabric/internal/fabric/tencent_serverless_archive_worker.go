package fabric

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strconv"

	"github.com/klauspost/compress/zstd"
	cos "github.com/tencentyun/cos-go-sdk-v5"
)

func RunServerlessArchiveWorker(ctx context.Context, action string, env func(string) string) error {
	key := env("OPL_ARCHIVE_OBJECT_KEY")
	if !uniqueServerlessPath(key) || env("RUN_TENCENT_CREATE_RELEASE_EXECUTION") != "1" {
		return ErrProviderPlanInvalid
	}
	client, err := NewTencentServerlessCOS(env("OPL_ARCHIVE_BUCKET"), env("OPL_ARCHIVE_REGION"), env)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp("/scratch", "archive-*.tar.zst")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	switch action {
	case "archive":
		return createServerlessArchive(ctx, client, file, key)
	case "restore":
		size, err := strconv.ParseInt(env("OPL_ARCHIVE_SIZE_BYTES"), 10, 64)
		fact := ArchiveFact{Key: key, SHA256: env("OPL_ARCHIVE_SHA256"), SizeBytes: size}
		if err != nil || !fact.Valid() {
			return ErrArchiveIntegrity
		}
		if _, err = client.download(ctx, fact, file); err != nil {
			return err
		}
		if _, err = file.Seek(0, io.SeekStart); err != nil {
			return err
		}
		reader, err := zstd.NewReader(file)
		if err != nil {
			return err
		}
		defer reader.Close()
		tar := exec.CommandContext(ctx, "tar", "--extract", "--file=-", "--directory=/workspace", "--numeric-owner", "--same-permissions")
		tar.Stdin = reader
		return tar.Run()
	default:
		return ErrProviderPlanInvalid
	}
}

func createServerlessArchive(ctx context.Context, client *tencentServerlessCOS, file *os.File, key string) error {
	hash := sha256.New()
	encoder, err := zstd.NewWriter(io.MultiWriter(file, hash), zstd.WithEncoderConcurrency(1))
	if err != nil {
		return err
	}
	tar := exec.CommandContext(ctx, "tar", "--create", "--file=-", "--directory=/workspace", "--numeric-owner", "--sparse", ".")
	tar.Stdout = encoder
	if err = errors.Join(tar.Run(), encoder.Close()); err != nil {
		return err
	}
	info, err := file.Stat()
	if err != nil {
		return err
	}
	fact := ArchiveFact{Key: key, SHA256: hex.EncodeToString(hash.Sum(nil)), SizeBytes: info.Size()}
	head, err := client.Head(ctx, key)
	if err == nil {
		if head.ArchiveFact != fact {
			return ErrArchiveIntegrity
		}
		_, err = client.Verify(ctx, fact)
		return err
	}
	if !errors.Is(err, ErrArchiveAbsent) {
		return err
	}
	headers := http.Header{}
	headers.Set("x-cos-meta-sha256", fact.SHA256)
	headers.Set("x-cos-meta-size-bytes", strconv.FormatInt(fact.SizeBytes, 10))
	_, _, err = client.client.Object.Upload(ctx, key, file.Name(), &cos.MultiUploadOptions{
		PartSize: 32, ThreadPoolSize: 2,
		OptIni: &cos.InitiateMultipartUploadOptions{
			ACLHeaderOptions:       &cos.ACLHeaderOptions{XCosACL: "private"},
			ObjectPutHeaderOptions: &cos.ObjectPutHeaderOptions{XCosMetaXXX: &headers, ContentType: "application/zstd", XCosServerSideEncryption: "AES256"},
		},
	})
	if err != nil {
		return fmt.Errorf("%w: COS upload", ErrServerlessUnavailable)
	}
	return nil
}
