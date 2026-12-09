// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package export

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/stretchr/testify/require"
)

// fakeS3 is an in-memory S3.
type fakeS3 struct {
	mut     sync.Mutex
	objects map[string][]byte
	uploads map[string]map[int32][]byte
	aborted int
	// failPart makes UploadPart fail for this part number.
	failPart int32
	nextID   int
}

func newFakeS3() *fakeS3 {
	return &fakeS3{objects: map[string][]byte{}, uploads: map[string]map[int32][]byte{}}
}

func (f *fakeS3) PutObject(_ context.Context, in *s3.PutObjectInput, _ ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
	data, err := io.ReadAll(in.Body)
	if err != nil {
		return nil, err
	}
	f.mut.Lock()
	defer f.mut.Unlock()
	f.objects[*in.Bucket+"/"+*in.Key] = data
	return &s3.PutObjectOutput{}, nil
}

func (f *fakeS3) CreateMultipartUpload(_ context.Context, _ *s3.CreateMultipartUploadInput, _ ...func(*s3.Options)) (*s3.CreateMultipartUploadOutput, error) {
	f.mut.Lock()
	defer f.mut.Unlock()
	f.nextID++
	id := fmt.Sprintf("upload-%d", f.nextID)
	f.uploads[id] = map[int32][]byte{}
	return &s3.CreateMultipartUploadOutput{UploadId: aws.String(id)}, nil
}

func (f *fakeS3) UploadPart(_ context.Context, in *s3.UploadPartInput, _ ...func(*s3.Options)) (*s3.UploadPartOutput, error) {
	if f.failPart != 0 && *in.PartNumber == f.failPart {
		return nil, errors.New("injected failure")
	}
	data, err := io.ReadAll(in.Body)
	if err != nil {
		return nil, err
	}
	f.mut.Lock()
	defer f.mut.Unlock()
	f.uploads[*in.UploadId][*in.PartNumber] = data
	return &s3.UploadPartOutput{ETag: aws.String(fmt.Sprintf("etag-%d", *in.PartNumber))}, nil
}

func (f *fakeS3) CompleteMultipartUpload(_ context.Context, in *s3.CompleteMultipartUploadInput, _ ...func(*s3.Options)) (*s3.CompleteMultipartUploadOutput, error) {
	f.mut.Lock()
	defer f.mut.Unlock()
	parts := f.uploads[*in.UploadId]
	var buf bytes.Buffer
	for i, p := range in.MultipartUpload.Parts {
		if *p.PartNumber != int32(i+1) {
			return nil, fmt.Errorf("parts out of order: %d at %d", *p.PartNumber, i)
		}
		buf.Write(parts[*p.PartNumber])
	}
	f.objects[*in.Bucket+"/"+*in.Key] = buf.Bytes()
	delete(f.uploads, *in.UploadId)
	return &s3.CompleteMultipartUploadOutput{}, nil
}

func (f *fakeS3) AbortMultipartUpload(_ context.Context, in *s3.AbortMultipartUploadInput, _ ...func(*s3.Options)) (*s3.AbortMultipartUploadOutput, error) {
	f.mut.Lock()
	defer f.mut.Unlock()
	f.aborted++
	delete(f.uploads, *in.UploadId)
	return &s3.AbortMultipartUploadOutput{}, nil
}

func (f *fakeS3) GetObject(_ context.Context, in *s3.GetObjectInput, _ ...func(*s3.Options)) (*s3.GetObjectOutput, error) {
	f.mut.Lock()
	defer f.mut.Unlock()
	data, ok := f.objects[*in.Bucket+"/"+*in.Key]
	if !ok {
		return nil, &s3types.NoSuchKey{}
	}
	return &s3.GetObjectOutput{Body: io.NopCloser(bytes.NewReader(data))}, nil
}

func (f *fakeS3) ListObjectsV2(_ context.Context, in *s3.ListObjectsV2Input, _ ...func(*s3.Options)) (*s3.ListObjectsV2Output, error) {
	f.mut.Lock()
	defer f.mut.Unlock()
	var keys []string
	for k := range f.objects {
		if key, ok := strings.CutPrefix(k, *in.Bucket+"/"); ok && strings.HasPrefix(key, aws.ToString(in.Prefix)) {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	out := &s3.ListObjectsV2Output{}
	for _, k := range keys {
		out.Contents = append(out.Contents, s3types.Object{Key: aws.String(k)})
	}
	return out, nil
}

func (f *fakeS3) HeadBucket(context.Context, *s3.HeadBucketInput, ...func(*s3.Options)) (*s3.HeadBucketOutput, error) {
	return &s3.HeadBucketOutput{}, nil
}

func withPartSize(t *testing.T, size int) {
	old := s3PartSize
	s3PartSize = size
	t.Cleanup(func() { s3PartSize = old })
}

func testData(n int) []byte {
	data := make([]byte, n)
	for i := range data {
		data[i] = byte(i * 7)
	}
	return data
}

func TestUploadStream(t *testing.T) {
	ctx := context.Background()
	withPartSize(t, 1024)

	for _, size := range []int{0, 10, 1023, 1024, 1025, 5000, 8192} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			f := newFakeS3()
			data := testData(size)
			require.NoError(t, uploadStream(ctx, f, "b", "k", bytes.NewReader(data)))
			require.Equal(t, data, append([]byte{}, f.objects["b/k"]...))
			require.Empty(t, f.uploads)
		})
	}

	t.Run("a failed part aborts the upload", func(t *testing.T) {
		f := newFakeS3()
		f.failPart = 3
		err := uploadStream(ctx, f, "b", "k", bytes.NewReader(testData(10000)))
		require.Error(t, err)
		require.Equal(t, 1, f.aborted)
		require.NotContains(t, f.objects, "b/k")
	})
}

func TestStore(t *testing.T) {
	ctx := context.Background()
	withPartSize(t, 1024)
	data := testData(3000)
	sum := sha256.Sum256(data)

	t.Run("local then S3", func(t *testing.T) {
		dir := t.TempDir()
		f := newFakeS3()
		loc := S3Location{Bucket: "b", Prefix: "p"}.Join("cluster", "id")
		st := newStore(dir, &loc, f)

		info, err := st.Put(ctx, "a/b.bin", bytes.NewReader(data))
		require.NoError(t, err)
		require.Equal(t, hex.EncodeToString(sum[:]), info.SHA256)
		require.EqualValues(t, len(data), info.Size)
		require.Equal(t, "pending", info.Destinations[DestS3])
		require.Empty(t, f.objects, "nothing is uploaded before Flush")

		local, err := os.ReadFile(filepath.Join(dir, "a", "b.bin"))
		require.NoError(t, err)
		require.Equal(t, data, local)

		require.Empty(t, st.Flush(ctx))
		require.Equal(t, data, f.objects["b/p/cluster/id/a/b.bin"])
		snap := st.snapshot()
		require.True(t, snap["a/b.bin"].OKIn(DestLocal))
		require.True(t, snap["a/b.bin"].OKIn(DestS3))

		require.NoError(t, st.writeManifest(ctx, []byte(`{}`)))
		require.Contains(t, f.objects, "b/p/cluster/id/"+ManifestName)
		require.FileExists(t, filepath.Join(dir, ManifestName))
		require.Equal(t, map[string]string{DestLocal: dir, DestS3: "s3://b/p/cluster/id"}, st.roots())
	})

	t.Run("S3 only", func(t *testing.T) {
		f := newFakeS3()
		loc := S3Location{Bucket: "b"}
		st := newStore("", &loc, f)
		info, err := st.Put(ctx, "x.bin", bytes.NewReader(data))
		require.NoError(t, err)
		require.Equal(t, StatusOK, info.Destinations[DestS3])
		require.Equal(t, data, f.objects["b/x.bin"])
	})

	t.Run("invalid names", func(t *testing.T) {
		st := newStore(t.TempDir(), nil, nil)
		for _, name := range []string{"", "/abs", "../up", "a/../../b"} {
			_, err := st.Put(ctx, name, bytes.NewReader(nil))
			require.Error(t, err, name)
		}
	})

	t.Run("prefixed and recording outputs", func(t *testing.T) {
		st := newStore(t.TempDir(), nil, nil)
		rec := &recordingOutput{out: st}
		require.NoError(t, putBytes(ctx, prefixedOutput{out: rec, prefix: "mattermost"}, "summary.json", []byte("{}")))
		require.Equal(t, []string{"mattermost/summary.json"}, rec.objects())
	})
}

func TestParseS3URL(t *testing.T) {
	loc, err := ParseS3URL("s3://bucket/a/b/")
	require.NoError(t, err)
	require.Equal(t, S3Location{Bucket: "bucket", Prefix: "a/b"}, loc)
	require.Equal(t, "a/b/c.json", loc.Key("c.json"))
	require.Equal(t, "s3://bucket/a/b", loc.String())

	_, err = ParseS3URL("https://bucket/a")
	require.Error(t, err)
	_, err = ParseS3URL("s3:///a")
	require.Error(t, err)
}

// staticSource is an awsConfigSource whose credentials can be swapped.
type staticSource struct {
	mut sync.Mutex
	key string
}

func (s *staticSource) GetAWSConfig() (aws.Config, error) {
	s.mut.Lock()
	defer s.mut.Unlock()
	key := s.key
	return aws.Config{Region: "us-east-1", Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
		return aws.Credentials{AccessKeyID: key, SecretAccessKey: "secret"}, nil
	})}, nil
}

func TestRefreshingProvider(t *testing.T) {
	src := &staticSource{key: "first"}
	cfg, err := newAWSConfig(src)
	require.NoError(t, err)
	creds, err := cfg.Credentials.Retrieve(context.Background())
	require.NoError(t, err)
	require.Equal(t, "first", creds.AccessKeyID)

	src.mut.Lock()
	src.key = "second"
	src.mut.Unlock()
	creds, err = cfg.Credentials.Retrieve(context.Background())
	require.NoError(t, err)
	require.Equal(t, "second", creds.AccessKeyID)
}
