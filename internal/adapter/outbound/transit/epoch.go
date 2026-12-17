package transit

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/peer"
)

// ErrNoEpoch marks a missing entry, which is seeded before the first deployment (LLD §8.1 item 2).
var ErrNoEpoch = errors.New("the restore epoch entry does not exist")

// ReadEpoch reads the highest restore epoch ever published (LLD §9.1 step 3).
func (c *Client) ReadEpoch(ctx context.Context) (int, error) {
	var resp struct {
		Data struct {
			Data struct {
				Epoch int `json:"epoch"`
			} `json:"data"`
		} `json:"data"`
	}
	path := fmt.Sprintf("/v1/%s/data/%s", url.PathEscape(c.cfg.EpochKVMount), strings.Trim(c.cfg.EpochKVPath, "/"))
	err := c.do(ctx, http.MethodGet, path, nil, &resp)
	var se *peer.StatusError
	switch {
	case errors.As(err, &se) && se.Status == http.StatusNotFound:
		return 0, ErrNoEpoch
	case err != nil:
		return 0, err
	}
	return resp.Data.Data.Epoch, nil
}
