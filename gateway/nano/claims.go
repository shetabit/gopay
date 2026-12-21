package nano

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/shetabit/gopay"
)

// Claims remember the sends that paid orders, so that a send pays one
// order, and an order is paid by one send. The servers of a shop share
// them: a table with a unique key for the block and one for the order
// does, and so does a ClaimsDir for the processes of a host.
type Claims interface {
	// Claim records that the block of the hash pays the order. It reports
	// false if it recorded that before, and fails with an error that wraps
	// ErrClaimed if the block paid another order, or another block paid
	// the order.
	Claim(ctx context.Context, hash, orderID string) (bool, error)
}

// ErrClaimed is the error of a block or an order that another payment
// claimed.
var ErrClaimed = fmt.Errorf("%w: claimed by another payment", gopay.ErrMismatch)

var blockHash = regexp.MustCompile(`^[0-9A-F]{64}$`)

// ClaimsDir keeps the claims as files of a directory: one for each block
// and one for each order. A claim makes a new file, which the system
// creates once with its content, so the processes that share the
// directory need no lock, and a claim outlives them.
type ClaimsDir struct {
	dir string
}

// NewClaimsDir returns the claims of the directory, which it makes if it
// does not exist.
func NewClaimsDir(dir string) (*ClaimsDir, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return &ClaimsDir{dir: dir}, nil
}

// Claim records that the block of the hash pays the order.
func (c *ClaimsDir) Claim(ctx context.Context, hash, orderID string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	hash = strings.ToUpper(hash)
	if !blockHash.MatchString(hash) {
		return false, errors.New("a block hash is 64 hexadecimal digits")
	}
	if orderID == "" {
		return false, errors.New("a claim needs an order")
	}
	sum := sha256.Sum256([]byte(orderID))
	order := filepath.Join(c.dir, "order-"+hex.EncodeToString(sum[:]))
	switch paidBy, created, err := c.create(order, hash); {
	case err != nil:
		return false, err
	case !created && paidBy == hash:
		return false, nil
	case !created:
		return false, fmt.Errorf("%w: the order was paid by the block %s", ErrClaimed, paidBy)
	}
	switch paid, created, err := c.create(filepath.Join(c.dir, "block-"+hash), orderID); {
	case err != nil, !created && paid != orderID:
		// The order stays free for the block that pays it.
		_ = os.Remove(order)
		if err != nil {
			return false, err
		}
		return false, fmt.Errorf("%w: the block paid the order %q", ErrClaimed, paid)
	}
	return true, nil
}

// create makes the file with the content, unless it exists: then it
// returns the content of the file.
func (c *ClaimsDir) create(name, content string) (existing string, created bool, err error) {
	// The content goes to a file of its own first, so that the file has it
	// once it has its name.
	tmp, err := os.CreateTemp(c.dir, ".claim-*")
	if err != nil {
		return "", false, err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString(content)
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return "", false, err
	}
	switch err := os.Link(tmp.Name(), name); {
	case err == nil:
		return "", true, nil
	case !errors.Is(err, fs.ErrExist):
		return "", false, err
	}
	data, err := os.ReadFile(name)
	return string(data), false, err
}
