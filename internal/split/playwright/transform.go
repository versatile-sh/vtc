package playwright

const (
	transformEnv    = "PLAYWRIGHT_TRANSFORM_CACHE_DIR"
	transformOldEnv = "PWTEST_CACHE_DIR"
)

// TransformEnv names the folder a plain run whose temp folder is temp keeps its transformed specs in, under the public variable and the one
// older versions read, or nothing when has reports that the user chose one.
func TransformEnv(temp string, has func(name string) bool) map[string]string {
	if temp == "" || has(transformEnv) || has(transformOldEnv) {
		return nil
	}
	dir := transformDir(temp)
	return map[string]string{transformEnv: dir, transformOldEnv: dir}
}
