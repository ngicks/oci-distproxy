package exportdriver

import (
	"path"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrypath"
)

// UploadsDir holds the uploads in progress of every export layout. The dot
// keeps it apart from the names the layouts store.
const UploadsDir = "/.uploads"

// UploadPath returns the path of the upload file rest of upload id in the
// repository name.
func UploadPath(name, id, rest string) string {
	return path.Join(UploadsDir, name, id, rest)
}

// RepositoryUploads returns the directory of the uploads of the repository
// name.
func RepositoryUploads(name string) string {
	return path.Join(UploadsDir, name)
}

// PrefixChildren lists the registry directory p of kind
// registrypath.KindPrefix.
func PrefixChildren(p string) []string {
	switch p {
	case "/":
		return []string{"/docker"}
	case "/docker":
		return []string{"/docker/registry"}
	case "/docker/registry":
		return []string{registrypath.Root}
	default:
		return []string{registrypath.BlobsRoot, registrypath.RepositoriesRoot}
	}
}
