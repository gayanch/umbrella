package srcinfo

import "strings"

// checksumAlgos lists the checksum array keys makepkg may emit, in the order
// they are reported per source.
var checksumAlgos = []string{
	"cksums", "b2sums", "sha512sums", "sha384sums", "sha256sums",
	"sha224sums", "sha1sums", "md5sums", "sums",
}

// newSource parses one entry of a source array. Entries may carry an
// explicit local name (`filename::URL`), a version-control scheme
// (`git+https://...` with a `#tag=...` fragment) or be plain local paths.
func newSource(entry string) Source {
	s := Source{Location: entry}

	// explicit filename prefix: filename::URL
	if i := strings.Index(entry, "::"); i >= 0 {
		s.Filename = entry[:i]
		entry = entry[i+2:]
		s.Location = entry
	}

	switch {
	case strings.Contains(entry, "://"):
		s.Protocol = entry[:strings.Index(entry, "://")]
		if s.Filename == "" {
			s.Filename = deriveFilename(entry)
		}
	default:
		s.Protocol = "local"
		if s.Filename == "" {
			s.Filename = entry[strings.LastIndexByte(entry, '/')+1:]
		}
	}
	return s
}

// deriveFilename trims URL fragments (#tag=..., #branch=...) and queries,
// then takes the last path segment — the local name makepkg would use.
func deriveFilename(entry string) string {
	if i := strings.IndexAny(entry, "#?"); i >= 0 {
		entry = entry[:i]
	}
	entry = strings.TrimSuffix(entry, "/")
	return entry[strings.LastIndexByte(entry, '/')+1:]
}
