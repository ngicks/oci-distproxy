package distproxy

import (
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ngicks/option/und"
)

func TestLoadConfigS3Layers(t *testing.T) {
	path := writeFile(t, "config.yaml", `store:
  layout: flat
  s3:
    bucket: from-file
    prefix: file/prefix
    region: eu-west-1
    endpoint: http://file:7070
`)

	cfg, warnings, err := LoadConfig(LoadConfigOption{
		Path: path,
		LookupEnv: lookupIn(map[string]string{
			"OCI_DISTPROXY_STORE_S3_PREFIX":     "env/prefix",
			"OCI_DISTPROXY_STORE_S3_REGION":     "us-east-1",
			"OCI_DISTPROXY_STORE_S3_PATH_STYLE": "true",
		}),
		Flags: ConfigPartial{
			Store: und.Defined(StoreConfigPartial{
				S3: und.Defined(S3ConfigPartial{Region: und.Defined("ap-northeast-1")}),
			}),
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	if len(warnings) != 0 {
		t.Errorf("warnings = %v, want none", warnings)
	}

	want := S3Config{
		Bucket:    "from-file",
		Prefix:    "env/prefix",
		Region:    "ap-northeast-1",
		Endpoint:  "http://file:7070",
		PathStyle: true,
	}
	if !reflect.DeepEqual(cfg.Store.S3, want) {
		t.Errorf("store.s3 = %+v, want %+v", cfg.Store.S3, want)
	}
}

func TestLoadConfigS3Env(t *testing.T) {
	cfg, _, err := LoadConfig(LoadConfigOption{
		Path: filepath.Join(t.TempDir(), "absent.yaml"),
		LookupEnv: lookupIn(map[string]string{
			"OCI_DISTPROXY_STORE_S3_BUCKET":     "b",
			"OCI_DISTPROXY_STORE_S3_PREFIX":     "p",
			"OCI_DISTPROXY_STORE_S3_REGION":     "r",
			"OCI_DISTPROXY_STORE_S3_ENDPOINT":   "http://e",
			"OCI_DISTPROXY_STORE_S3_PATH_STYLE": "1",
		}),
	})
	if err != nil {
		t.Fatal(err)
	}

	want := S3Config{Bucket: "b", Prefix: "p", Region: "r", Endpoint: "http://e", PathStyle: true}
	if !reflect.DeepEqual(cfg.Store.S3, want) {
		t.Errorf("store.s3 = %+v, want %+v", cfg.Store.S3, want)
	}

	_, _, err = LoadConfig(LoadConfigOption{
		Path:      filepath.Join(t.TempDir(), "absent.yaml"),
		LookupEnv: lookupIn(map[string]string{"OCI_DISTPROXY_STORE_S3_PATH_STYLE": "maybe"}),
	})
	if err == nil || !strings.Contains(err.Error(), "OCI_DISTPROXY_STORE_S3_PATH_STYLE") {
		t.Errorf("LoadConfig with an invalid bool = %v, want an error naming the variable", err)
	}
}

func TestLoadConfigS3UnknownKeyWarns(t *testing.T) {
	path := writeFile(t, "config.yaml", "store:\n  s3:\n    bucket: b\n    secret_key: x\n")

	cfg, warnings, err := LoadConfig(LoadConfigOption{Path: path, LookupEnv: lookupIn(nil)})
	if err != nil {
		t.Fatal(err)
	}

	if cfg.Store.S3.Bucket != "b" || cfg.Store.S3.Unknown != nil {
		t.Errorf("store.s3 = %+v, want bucket b and no unknown keys", cfg.Store.S3)
	}

	if len(warnings) != 1 || !errors.Is(warnings[0], ErrUnknownKey) ||
		!strings.HasSuffix(warnings[0].Error(), " store.s3.secret_key") {
		t.Errorf("warnings = %v, want one about store.s3.secret_key", warnings)
	}
}
