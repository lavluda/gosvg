module github.com/lavluda/gosvg

go 1.27

// v1.12.0 compiles a choice between two floats wrong on amd64 (wazero#2534). Use a release when one has the fix.
require github.com/tetratelabs/wazero v1.12.1-0.20261207235831-403749ff39e0

require golang.org/x/sys v0.44.0 // indirect

retract v0.1.0 // draws some filters wrong on amd64
