package diag

// RedactBytes removes secrets, common credential patterns, and the home
// directory path from b, returning the redacted copy and the number of
// redactions made.
func RedactBytes(b []byte, secrets [][]byte, home string) ([]byte, int) {
	r := newRedactor(secrets, home)
	out := r.redact(append([]byte(nil), b...))
	return out, r.count
}

// RedactString is RedactBytes for a string.
func RedactString(s string, secrets [][]byte, home string) (string, int) {
	out, n := RedactBytes([]byte(s), secrets, home)
	return string(out), n
}
