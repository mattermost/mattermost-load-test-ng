// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package export

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
)

// s3PartSize is the multipart upload part size. With the S3 limit of 10000
// parts it allows objects of up to ~640 GiB. A variable so tests can lower it.
var s3PartSize = 64 << 20

// s3UploadConcurrency is the number of parts uploaded in parallel per object.
const s3UploadConcurrency = 4

// s3API is the subset of the S3 client used by this package; it lets tests use a fake.
type s3API interface {
	PutObject(ctx context.Context, in *s3.PutObjectInput, opts ...func(*s3.Options)) (*s3.PutObjectOutput, error)
	CreateMultipartUpload(ctx context.Context, in *s3.CreateMultipartUploadInput, opts ...func(*s3.Options)) (*s3.CreateMultipartUploadOutput, error)
	UploadPart(ctx context.Context, in *s3.UploadPartInput, opts ...func(*s3.Options)) (*s3.UploadPartOutput, error)
	CompleteMultipartUpload(ctx context.Context, in *s3.CompleteMultipartUploadInput, opts ...func(*s3.Options)) (*s3.CompleteMultipartUploadOutput, error)
	AbortMultipartUpload(ctx context.Context, in *s3.AbortMultipartUploadInput, opts ...func(*s3.Options)) (*s3.AbortMultipartUploadOutput, error)
	GetObject(ctx context.Context, in *s3.GetObjectInput, opts ...func(*s3.Options)) (*s3.GetObjectOutput, error)
	ListObjectsV2(ctx context.Context, in *s3.ListObjectsV2Input, opts ...func(*s3.Options)) (*s3.ListObjectsV2Output, error)
	HeadBucket(ctx context.Context, in *s3.HeadBucketInput, opts ...func(*s3.Options)) (*s3.HeadBucketOutput, error)
}

// S3Location is a bucket plus a key prefix.
type S3Location struct {
	Bucket string
	Prefix string
}

// ParseS3URL parses s3://bucket/prefix.
func ParseS3URL(raw string) (S3Location, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return S3Location{}, err
	}
	if u.Scheme != "s3" || u.Host == "" {
		return S3Location{}, fmt.Errorf("invalid S3 URL %q: expected s3://bucket/prefix", raw)
	}
	return S3Location{Bucket: u.Host, Prefix: strings.Trim(u.Path, "/")}, nil
}

// String returns the s3:// URL of the location.
func (l S3Location) String() string {
	if l.Prefix == "" {
		return "s3://" + l.Bucket
	}
	return "s3://" + l.Bucket + "/" + l.Prefix
}

// Key returns the object key for name under the location.
func (l S3Location) Key(name string) string {
	if l.Prefix == "" {
		return name
	}
	return path.Join(l.Prefix, name)
}

// Join returns a sub-location.
func (l S3Location) Join(elems ...string) S3Location {
	return S3Location{Bucket: l.Bucket, Prefix: path.Join(append([]string{l.Prefix}, elems...)...)}
}

// uploadStream uploads everything read from r to bucket/key. Small payloads use
// a single PutObject; larger ones a multipart upload that is aborted on error.
func uploadStream(ctx context.Context, client s3API, bucket, key string, r io.Reader) error {
	first := make([]byte, s3PartSize)
	n, err := io.ReadFull(r, first)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return err
	}
	if n < s3PartSize {
		_, err := client.PutObject(ctx, &s3.PutObjectInput{
			Bucket:        aws.String(bucket),
			Key:           aws.String(key),
			Body:          bytes.NewReader(first[:n]),
			ContentLength: aws.Int64(int64(n)),
		})
		return err
	}

	created, err := client.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return fmt.Errorf("failed to create multipart upload: %w", err)
	}
	uploadID := created.UploadId

	abort := func(cause error) error {
		// Use a fresh context: ctx may be the reason we are aborting.
		_, abortErr := client.AbortMultipartUpload(context.Background(), &s3.AbortMultipartUploadInput{
			Bucket:   aws.String(bucket),
			Key:      aws.String(key),
			UploadId: uploadID,
		})
		if abortErr != nil {
			return fmt.Errorf("%w (and aborting the multipart upload failed: %v)", cause, abortErr)
		}
		return cause
	}

	var (
		mut      sync.Mutex
		parts    []s3types.CompletedPart
		firstErr error
		wg       sync.WaitGroup
		sem      = make(chan struct{}, s3UploadConcurrency)
	)
	setErr := func(err error) {
		mut.Lock()
		defer mut.Unlock()
		if firstErr == nil {
			firstErr = err
		}
	}
	failed := func() bool {
		mut.Lock()
		defer mut.Unlock()
		return firstErr != nil
	}

	upload := func(num int32, data []byte) {
		defer wg.Done()
		defer func() { <-sem }()
		out, err := client.UploadPart(ctx, &s3.UploadPartInput{
			Bucket:        aws.String(bucket),
			Key:           aws.String(key),
			UploadId:      uploadID,
			PartNumber:    aws.Int32(num),
			Body:          bytes.NewReader(data),
			ContentLength: aws.Int64(int64(len(data))),
		})
		if err != nil {
			setErr(fmt.Errorf("failed to upload part %d: %w", num, err))
			return
		}
		mut.Lock()
		parts = append(parts, s3types.CompletedPart{ETag: out.ETag, PartNumber: aws.Int32(num)})
		mut.Unlock()
	}

	partNum := int32(1)
	sem <- struct{}{}
	wg.Add(1)
	go upload(partNum, first)

	for !failed() {
		buf := make([]byte, s3PartSize)
		n, err := io.ReadFull(r, buf)
		if n > 0 {
			partNum++
			if partNum > 10000 {
				setErr(errors.New("object too large: exceeded 10000 parts"))
				break
			}
			sem <- struct{}{}
			wg.Add(1)
			go upload(partNum, buf[:n])
		}
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			break
		}
		if err != nil {
			setErr(err)
			break
		}
	}
	wg.Wait()

	if firstErr != nil {
		return abort(firstErr)
	}

	sortParts(parts)
	if _, err := client.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{
		Bucket:          aws.String(bucket),
		Key:             aws.String(key),
		UploadId:        uploadID,
		MultipartUpload: &s3types.CompletedMultipartUpload{Parts: parts},
	}); err != nil {
		return abort(fmt.Errorf("failed to complete multipart upload: %w", err))
	}

	return nil
}

func sortParts(parts []s3types.CompletedPart) {
	for i := 1; i < len(parts); i++ {
		for j := i; j > 0 && *parts[j].PartNumber < *parts[j-1].PartNumber; j-- {
			parts[j], parts[j-1] = parts[j-1], parts[j]
		}
	}
}

// uploadFile uploads a local file to bucket/key.
func uploadFile(ctx context.Context, client s3API, bucket, key, filePath string) error {
	f, err := os.Open(filePath)
	if err != nil {
		return err
	}
	defer f.Close()
	return uploadStream(ctx, client, bucket, key, f)
}

// listObjects returns all keys under prefix.
func listObjects(ctx context.Context, client s3API, bucket, prefix string) ([]string, error) {
	var keys []string
	var token *string
	for {
		out, err := client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{
			Bucket:            aws.String(bucket),
			Prefix:            aws.String(prefix),
			ContinuationToken: token,
		})
		if err != nil {
			return nil, err
		}
		for _, obj := range out.Contents {
			keys = append(keys, aws.ToString(obj.Key))
		}
		if !aws.ToBool(out.IsTruncated) {
			return keys, nil
		}
		token = out.NextContinuationToken
	}
}

// downloadObject writes bucket/key to dst, creating parent directories.
func downloadObject(ctx context.Context, client s3API, bucket, key, dst string) error {
	out, err := client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return err
	}
	defer out.Body.Close()

	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp := dst + ".partial"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, out.Body); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

// readObject returns the content of bucket/key.
func readObject(ctx context.Context, client s3API, bucket, key string) ([]byte, error) {
	out, err := client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return nil, err
	}
	defer out.Body.Close()
	return io.ReadAll(out.Body)
}
