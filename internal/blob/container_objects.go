package blob

import (
	"context"
	"io"
)

// Container objects share the configured durable backend, outside the
// account blob keyspace and its ownership, quota and collection lifecycle.
func (s *Store) PutContainerObject(ctx context.Context, id string, r io.ReadSeeker, n int64, sum string) error {
	return s.backend.putStream(ctx, "containers/"+id, r, n, sum, "")
}
func (s *Store) OpenContainerObject(ctx context.Context, id string, size, offset int64) (io.ReadCloser, error) {
	return s.backend.openRange(ctx, "containers/"+id, size, offset, size-offset)
}
func (s *Store) RemoveContainerObject(ctx context.Context, id string) error {
	return s.backend.remove(ctx, "containers/"+id)
}
