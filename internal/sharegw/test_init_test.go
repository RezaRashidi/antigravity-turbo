package sharegw

// Lower scrypt work factor strictly inside go test binaries so -race tests stay fast
// while production builds always retain the default 16384 cost parameter.
func init() {
	scryptCostN = 1024
}
