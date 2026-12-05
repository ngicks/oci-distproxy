package distproxy

// S3Config locates a store in an S3-compatible bucket. Bucket selects the
// store. The credentials come from the default credential chain of the AWS
// SDK only, so no field holds a secret.
type S3Config struct {
	// Bucket is the bucket of the store.
	//
	//kama:partial:flag name="s3-bucket", usage="bucket of an s3 store"
	Bucket string `json:"bucket" yaml:"bucket" env:"BUCKET"`
	// Prefix is the key prefix of the store inside the bucket.
	//
	//kama:partial:flag name="s3-prefix", usage="key prefix of the store inside the bucket"
	Prefix string `json:"prefix" yaml:"prefix" env:"PREFIX"`
	// Region is the region of the bucket.
	//
	//kama:partial:flag name="s3-region", usage="region of the bucket"
	Region string `json:"region" yaml:"region" env:"REGION"`
	// Endpoint is the url of an S3-compatible service.
	// Empty selects AWS S3.
	//
	//kama:partial:flag name="s3-endpoint", usage="endpoint url of an s3-compatible service"
	Endpoint string `json:"endpoint" yaml:"endpoint" env:"ENDPOINT"`
	// PathStyle puts the bucket in the url path instead of the host name.
	//
	//kama:partial:flag name="s3-path-style", usage="address the bucket in the path"
	PathStyle bool `json:"path_style" yaml:"path_style" env:"PATH_STYLE"`
	// Unknown captures the keys of a config file that name no field.
	Unknown map[string]any `json:",embed" yaml:"-"`
}
