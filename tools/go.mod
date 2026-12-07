// The code-generation and license tools, kept out of the library's go.mod so
// that a module using pcsc does not inherit them. Run them from the repository
// root with: go tool -modfile=tools/go.mod <tool>
module github.com/smartcard-go/pcsc/tools

go 1.27

require (
	github.com/Microsoft/go-winio v0.6.4 // indirect
	github.com/dmarkham/enumer v1.7.2 // indirect
	github.com/emirpasic/gods v1.18.1 // indirect
	github.com/go-logr/logr v1.4.4 // indirect
	github.com/golang/groupcache v0.0.0-20241129210726-2c02b8208cf8 // indirect
	github.com/google/go-licenses/v2 v2.0.1 // indirect
	github.com/google/licenseclassifier v0.0.0-20210722185704-3043a050f148 // indirect; pinned: go-licenses v1.6.0 fails at run time with a later one
	github.com/inconshreveable/mousetrap v1.1.0 // indirect
	github.com/jbenet/go-context v0.0.0-20150711004518-d14ea06fba99 // indirect
	github.com/kevinburke/ssh_config v1.6.0 // indirect
	github.com/mitchellh/go-homedir v1.1.0 // indirect
	github.com/otiai10/copy v1.10.0 // indirect; pinned: go-licenses v1.6.0 does not build against a later one
	github.com/otiai10/mint v1.6.3 // indirect
	github.com/pascaldekloe/name v1.0.1 // indirect
	github.com/sergi/go-diff v1.4.5 // indirect
	github.com/spf13/cobra v1.10.2 // indirect
	github.com/spf13/pflag v1.1.0 // indirect
	github.com/src-d/gcfg v1.4.0 // indirect
	github.com/xanzy/ssh-agent v0.3.3 // indirect
	go.opencensus.io v0.24.0 // indirect
	golang.org/x/crypto v0.59.0 // indirect
	golang.org/x/crypto/openpgp v0.1.0-deprecated // indirect
	golang.org/x/mod v0.43.0 // indirect
	golang.org/x/net v0.63.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/sys v0.50.0 // indirect
	golang.org/x/text v0.44.0 // indirect
	golang.org/x/tools v0.53.0 // indirect
	gopkg.in/src-d/go-billy.v4 v4.3.2 // indirect
	gopkg.in/src-d/go-git.v4 v4.13.1 // indirect
	gopkg.in/warnings.v0 v0.1.2 // indirect
	k8s.io/klog/v2 v2.140.0 // indirect
)

tool (
	github.com/dmarkham/enumer
	github.com/google/go-licenses
)
