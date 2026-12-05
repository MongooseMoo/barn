package metrics

import "expvar"

// WASMFaultsRecovered is a privileged guest-runtime diagnostic.
var WASMFaultsRecovered = expvar.NewInt("barn.wasm_faults_recovered")
