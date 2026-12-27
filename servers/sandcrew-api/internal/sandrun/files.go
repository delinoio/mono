// SPDX-License-Identifier: FSL-1.1-ALv2

package sandrun

import (
	"context"
	"errors"
	"io"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/uuidv7"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// ChunkSize is the largest chunk of WriteDevSessionFile.
const ChunkSize = 1 << 20

// Dev names one dev session and the acting user of its calls.
type Dev struct{ User, OrganizationID, ID string }

var errFile = connect.NewError(connect.CodeUnavailable, errors.New("SandRun returned an inconsistent file transfer"))

// WriteFile writes a whole guest file and checks the size that the guest
// reports. The file appears at path only after the last chunk.
func WriteFile(ctx context.Context, api API, dev Dev, path string, data []byte, mode uint32) error {
	id, err := uuidv7.NewString()
	if err != nil {
		return err
	}
	size := int64(len(data))
	for offset := 0; ; {
		n := min(len(data)-offset, ChunkSize)
		final := offset+n == len(data)
		res, err := api.WriteDevSessionFile(ctx, dev.User, &sandrunv1.WriteDevSessionFileRequest{
			OrganizationId: dev.OrganizationID, DevSessionId: dev.ID, WriteId: id, Path: path,
			Offset: int64(offset), Data: data[offset : offset+n], Mode: mode, Final: final,
		})
		if err != nil {
			return err
		}
		if final {
			if !res.Finished || res.SizeBytes != size {
				return errFile
			}
			return nil
		}
		offset += n
	}
}

// ReadFile passes the bytes of one snapshot of a guest file from offset to
// the callback. It continues the snapshot when SandRun rotates the stream, and
// fails after three consecutive attempts that deliver no data.
func ReadFile(ctx context.Context, api API, dev Dev, path string, offset int64, chunk func([]byte) error) error {
	id, err := uuidv7.NewString()
	if err != nil {
		return err
	}
	req := &sandrunv1.ReadDevSessionFileRequest{OrganizationId: dev.OrganizationID, DevSessionId: dev.ID, ReadId: id, Path: path, Offset: offset}
	for empty := 0; empty < 3; {
		done, progress, err := readOnce(ctx, api, dev.User, req, chunk)
		if err != nil || done {
			return err
		}
		if progress {
			empty = 0
		} else {
			empty++
		}
	}
	return errFile
}

func readOnce(ctx context.Context, api API, user string, req *sandrunv1.ReadDevSessionFileRequest, chunk func([]byte) error) (done, progress bool, err error) {
	stream, err := api.ReadDevSessionFile(ctx, user, req)
	if err != nil {
		return false, false, err
	}
	defer stream.Close()
	for {
		res, err := stream.Next()
		if errors.Is(err, io.EOF) {
			return false, progress, nil
		}
		if err != nil {
			return false, progress, err
		}
		if c := res.GetChunk(); c != nil {
			if c.Offset != req.Offset {
				return false, progress, errFile
			}
			if err := chunk(c.Data); err != nil {
				return false, progress, err
			}
			req.Offset += int64(len(c.Data))
			progress = progress || len(c.Data) > 0
		} else if res.GetEnd() != nil {
			return true, progress, nil
		}
	}
}

// Profiles returns every DEV_SESSION runner profile of the organization.
func Profiles(ctx context.Context, api API, user, org string) ([]*sandrunv1.DevSessionProfile, error) {
	var all []*sandrunv1.DevSessionProfile
	for token := ""; ; {
		res, err := api.ListDevSessionProfiles(ctx, user, &sandrunv1.ListDevSessionProfilesRequest{OrganizationId: org, PageSize: 200, PageToken: token})
		if err != nil {
			return nil, err
		}
		all = append(all, res.Profiles...)
		if token = res.NextPageToken; token == "" {
			return all, nil
		}
	}
}
