// The code-generation and license tools, kept out of the library's go.mod so
// that a module using pcsc does not inherit them. Run them from the repository
// root with: go tool -modfile=tools/go.mod <tool>
module github.com/smartcard-go/pcsc/tools

go 1.27

require (
	github.com/davecgh/go-spew v1.1.1 // indirect
	github.com/dmarkham/enumer v1.7.2 // indirect
	github.com/go-logr/logr v1.4.4 // indirect
	github.com/golang/groupcache v0.0.0-20241129210726-2c02b8208cf8 // indirect
	github.com/google/go-licenses/v2 v2.0.1 // indirect
	github.com/google/licenseclassifier/v2 v2.0.0 // indirect
	github.com/inconshreveable/mousetrap v1.1.0 // indirect
	github.com/otiai10/copy v1.10.0 // indirect
	github.com/otiai10/mint v1.6.3 // indirect
	github.com/pascaldekloe/name v1.0.1 // indirect
	github.com/sergi/go-diff v1.4.5 // indirect
	github.com/spf13/cobra v1.10.2 // indirect
	github.com/spf13/pflag v1.1.0 // indirect
	go.opencensus.io v0.24.0 // indirect
	golang.org/x/mod v0.43.0 // indirect
	golang.org/x/net v0.63.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/sys v0.50.0 // indirect
	golang.org/x/text v0.44.0 // indirect
	golang.org/x/tools v0.53.0 // indirect
	k8s.io/klog/v2 v2.140.0 // indirect
)

tool (
	github.com/dmarkham/enumer
	github.com/google/go-licenses/v2
)
