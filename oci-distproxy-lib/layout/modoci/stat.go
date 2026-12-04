package modoci

import (
	"context"
	"path"
	"time"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/exportdriver"
	rp "github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrypath"
)

// stat answers Stat for every registry path the layout can tell. A
// directory of the registry exists when the layout holds what the registry
// would keep below it.
func (d *driver) stat(
	ctx context.Context,
	p string,
	parsed rp.Path,
) (storagedriver.FileInfo, error) {
	switch parsed.Kind {
	case rp.KindPrefix:
		return exportdriver.DirInfo(p, time.Time{}), nil
	case rp.KindBlobData, rp.KindUpload, rp.KindReferrerLink:
		lp, _ := passthrough(parsed)
		return d.statInner(ctx, parsed, lp, false)
	case rp.KindUploads:
		return d.statInner(ctx, parsed, exportdriver.RepositoryUploads(parsed.Name), true)
	case rp.KindBlobDir:
		return d.statInner(ctx, parsed, blobPath(parsed.Digest), true)
	case rp.KindReferrerDir:
		return d.statInner(
			ctx, parsed, referrerFile(parsed.Name, parsed.Subject, parsed.Digest), true,
		)
	case rp.KindBlobs:
		return d.statInner(ctx, parsed, blobsDir, true)
	case rp.KindBlobAlg:
		return d.statInner(ctx, parsed, path.Join(blobsDir, parsed.Alg.String()), true)
	case rp.KindRepositories:
		return d.statInner(ctx, parsed, refsDir, true)
	case rp.KindRepository:
		return d.statInner(ctx, parsed, repoDir(parsed.Name), true)
	case rp.KindTags:
		return d.statInner(ctx, parsed, path.Join(repoDir(parsed.Name), tagDirName), true)
	case rp.KindRevisionAlg:
		return d.statInner(
			ctx, parsed, path.Join(repoDir(parsed.Name), "_"+parsed.Alg.String()), true,
		)
	case rp.KindReferrers:
		return d.statInner(ctx, parsed, referrersDir(parsed.Name), true)
	case rp.KindReferrerSubject:
		return d.statInner(ctx, parsed, subjectDir(parsed.Name, parsed.Subject), true)
	case rp.KindLayerLink, rp.KindLayerDir:
		content, fi, err := d.readLayerLink(ctx, parsed)
		if err != nil {
			return nil, err
		}

		return exportdriver.LinkInfo(p, parsed.Kind == rp.KindLayerDir, content, fi.ModTime()), nil
	case rp.KindRevisionLink, rp.KindTagCurrentLink:
		content, fi, err := d.readRefLink(ctx, parsed)
		if err != nil {
			return nil, err
		}

		return exportdriver.LinkInfo(p, false, content, fi.ModTime()), nil
	case rp.KindRevisionDir, rp.KindTagDir, rp.KindTagCurrentDir:
		r := refOf(parsed)

		fi, err := d.inner.Stat(ctx, r.indexFile())
		if err != nil {
			return nil, d.wrapRef("stat", r, parsed, r.indexFile(), err)
		}

		return exportdriver.DirInfo(p, fi.ModTime()), nil
	case rp.KindBlobFanout, rp.KindManifests, rp.KindRevisions,
		rp.KindReferrerSubjectAlg, rp.KindReferrerAlg:
		// These directories exist in the registry layout once they hold an
		// entry, which is what the layout can tell.
		children, err := d.list(ctx, p, parsed)
		if err != nil {
			return nil, err
		}

		if len(children) == 0 {
			return nil, d.notFound(parsed)
		}

		return exportdriver.DirInfo(p, time.Time{}), nil
	default:
		return nil, storagedriver.PathNotFoundError{Path: p, DriverName: driverName}
	}
}

// statInner stats lp and reports it under the registry path of p. asDir
// reports a file of the layout as a directory of the registry.
func (d *driver) statInner(
	ctx context.Context,
	p rp.Path,
	lp string,
	asDir bool,
) (storagedriver.FileInfo, error) {
	fi, err := d.inner.Stat(ctx, lp)
	if err != nil {
		return nil, d.wrap("stat", p, lp, err)
	}

	if asDir {
		return exportdriver.DirInfo(p.String(), fi.ModTime()), nil
	}

	return storagedriver.FileInfoInternal{FileInfoFields: storagedriver.FileInfoFields{
		Path:    p.String(),
		Size:    fi.Size(),
		ModTime: fi.ModTime(),
		IsDir:   fi.IsDir(),
	}}, nil
}
