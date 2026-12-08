package dissy

// Setup APIs used by examples panic on programming mistakes. Their internal
// validators retain ordinary error returns and preserve the original error.
func panicOnError(err error) {
	if err != nil {
		panic(err)
	}
}
