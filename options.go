package pcsc

import (
	"log/slog"
	"time"
)

// DefaultExchangeTimeout bounds one exchange, which SCardTransmit does not.
const DefaultExchangeTimeout = 2 * time.Minute

type config struct {
	logger          *slog.Logger
	exchangeTimeout time.Duration
	share           ShareMode
	protocols       Protocols
	closeWith       Disposition
	endWith         Disposition
	payloads        bool
}

var defaults = config{
	share:           Shared,
	protocols:       AnyProtocol,
	exchangeTimeout: DefaultExchangeTimeout,
}

// Option configures [Reader.Connect].
type Option func(*config)

// WithShareMode sets the share mode, [Shared] by default. [Exclusive] fails
// with [ErrSharingViolation] while anyone else holds the card. [Direct] connects
// to the reader whether or not it holds a card; the protocols are then ignored,
// and no transaction is taken.
func WithShareMode(m ShareMode) Option { return func(c *config) { c.share = m } }

// WithProtocols restricts the protocols to agree on, [AnyProtocol] by default.
func WithProtocols(p Protocols) Option { return func(c *config) { c.protocols = p } }

// WithCloseDisposition sets what [Conn.Close] does to the card, [Leave] by
// default.
func WithCloseDisposition(d Disposition) Option { return func(c *config) { c.closeWith = d } }

// WithEndDisposition sets the default disposition when a transaction ends,
// [Leave] by default. [EndWith] overrides it for an individual [Conn.Do] call.
func WithEndDisposition(d Disposition) Option { return func(c *config) { c.endWith = d } }

// WithExchangeTimeout bounds each exchange; zero waits indefinitely. A command
// cannot be canceled, so one that times out leaves the connection abandoned until it
// returns: see [ErrAbandoned].
func WithExchangeTimeout(d time.Duration) Option { return func(c *config) { c.exchangeTimeout = d } }

// WithLogger sends what the card does to l at debug level: connecting,
// transactions, and every command with its length and how long it took. Command
// and response bytes are left out, since they can be secret; see
// [WithPayloadLogging]. A nil logger logs nothing.
func WithLogger(l *slog.Logger) Option { return func(c *config) { c.logger = l } }

// WithPayloadLogging adds the bytes of every command and response to what
// [WithLogger] logs. They can hold PINs and keys: only switch it on to debug.
func WithPayloadLogging() Option { return func(c *config) { c.payloads = true } }

// TxOption configures one [Conn.Do].
type TxOption func(*txConfig)

type txConfig struct{ end Disposition }

// EndWith sets what happens to the card when the transaction ends, [Leave] by
// default.
func EndWith(d Disposition) TxOption { return func(c *txConfig) { c.end = d } }
