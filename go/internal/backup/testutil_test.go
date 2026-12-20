package backup

import (
	"compress/gzip"
	"encoding/json"
	"io"
)

func gzipWriter(w io.Writer) *gzip.Writer { return gzip.NewWriter(w) }

func jsonUnmarshal(b []byte, v any) error { return json.Unmarshal(b, v) }
