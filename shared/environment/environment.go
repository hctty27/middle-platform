// Package environment defines the external SDK environment compatibility mapping.
package environment

// Normalize maps accepted external environment values to canonical runtime environments.
// Do not rewrite the original HTTP request path: game request signatures cover it.
func Normalize(env string) (string, bool) {
	switch env {
	case "test", "review":
		return "test", true
	case "prod":
		return "prod", true
	default:
		return "", false
	}
}

// Equivalent compares runtime environments, including historical review orders.
func Equivalent(a, b string) bool {
	left, ok := Normalize(a)
	right, otherOK := Normalize(b)
	return ok && otherOK && left == right
}
