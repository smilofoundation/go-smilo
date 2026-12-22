// Copyright 2019 The go-smilo Authors
// Copyright 2016 The go-ethereum Authors
// This file is part of the go-ethereum library.
//
// The go-ethereum library is free software: you can redistribute it and/or modify
// it under the terms of the GNU Lesser General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// The go-ethereum library is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
// GNU Lesser General Public License for more details.
//
// You should have received a copy of the GNU Lesser General Public License
// along with the go-ethereum library. If not, see <http://www.gnu.org/licenses/>.

package privatetransactionmanager

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/ioutil"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

type storeRawReq struct {
	Payload string `json:"payload"`
	From    string `json:"from,omitempty"`
}

type storeRawResp struct {
	Key string `json:"key"`
}

func launchNode(cfgPath string) (*exec.Cmd, error) {
	cmd := exec.Command("constellation-node", cfgPath)
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	go io.Copy(os.Stderr, stderr)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	time.Sleep(100 * time.Millisecond)
	return cmd, nil
}

// requestTimeout is how long the vault has for a request and for its answer (a
// variable for the tests).
var requestTimeout = 5 * time.Second

// unixTransport sends the requests to the vault over its socket, each on a connection of its own. The URL has the scheme
// "http+unix" and any host: there is one socket. The connection is closed when the body of the answer is closed, read to its
// end or not: the client of net/http reads what is left of a body before it closes it, so on a connection which is not
// closed, an answer of any size is read whole (#294). The whole exchange has requestTimeout, also the reading of the body.
type unixTransport struct{ socketPath string }

func (t *unixTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL == nil || req.URL.Scheme != "http+unix" || req.URL.Host == "" {
		return nil, errors.New("unsupported protocol scheme or host: " + req.URL.String())
	}
	conn, err := net.DialTimeout("unix", t.socketPath, time.Second)
	if err != nil {
		return nil, err
	}
	conn.SetDeadline(time.Now().Add(requestTimeout))
	if err := req.Write(conn); err != nil {
		conn.Close()
		return nil, err
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), req)
	if err != nil {
		conn.Close()
		return nil, err
	}
	resp.Body = &connBody{ReadCloser: resp.Body, conn: conn}
	return resp, nil
}

// connBody closes the connection of the answer with its body.
type connBody struct {
	io.ReadCloser
	conn net.Conn
}

func (b *connBody) Close() error {
	b.conn.Close() // first: what is left of the body is not read from a connection which is closed
	return b.ReadCloser.Close()
}

func unixClient(socketPath string) *http.Client {
	return &http.Client{
		Transport: &unixTransport{socketPath: socketPath},
	}
}

func RunNode(socketPath string) error {
	c := unixClient(socketPath)
	res, err := c.Get("http+unix://c/upcheck")
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode == 200 {
		return nil
	}
	return errors.New("private transaction manager did not respond to upcheck request")
}

type Client struct {
	httpClient *http.Client
}

func (c *Client) PostData(pl []byte, b64From string, b64To []string) ([]byte, error) {
	buf := bytes.NewBuffer([]byte(base64.StdEncoding.EncodeToString(pl)))
	req, err := http.NewRequest("POST", "http+unix://c/sendraw", buf)
	if err != nil {
		return nil, err
	}
	if b64From != "" {
		req.Header.Set("c11n-from", b64From)
	}
	req.Header.Set("c11n-to", strings.Join(b64To, ","))
	req.Header.Set("Content-Type", "application/octet-stream")
	res, err := c.httpClient.Do(req)

	if res != nil {
		defer res.Body.Close()
	}
	if err != nil {
		return nil, err
	}
	if res.StatusCode != 200 {
		return nil, fmt.Errorf("non-200 status code: %+v", res)
	}

	return ioutil.ReadAll(base64.NewDecoder(base64.StdEncoding, res.Body))
}

func (c *Client) StorePayload(pl []byte, b64From string) ([]byte, error) {
	storeRawReq := &storeRawReq{
		Payload: base64.StdEncoding.EncodeToString(pl),
		From:    b64From,
	}
	buf := new(bytes.Buffer)
	if err := json.NewEncoder(buf).Encode(storeRawReq); err != nil {
		return nil, err
	}
	req, err := http.NewRequest("POST", "http+unix://c/storeraw", buf)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()

	if res.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("Non-200 status code, verify that tessera is running and version is 0.10.5+: %v", res)
	}

	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Non-200 status code: %+v", res)
	}
	// parse response
	var storeRawResp storeRawResp
	if err := json.NewDecoder(res.Body).Decode(&storeRawResp); err != nil {
		return nil, err
	}
	encryptedPayloadHash, err := base64.StdEncoding.DecodeString(storeRawResp.Key)
	if err != nil {
		return nil, err
	}
	return encryptedPayloadHash, nil
}

// PostDataRawTransaction asks the vault to send the payload which it holds under a hash (a raw transaction: /storeraw) to the
// recipients. The vault answers the key of the payload which the recipients got: the same hash when it is a vault which keeps
// it (MinRawVaultVersion). The hash goes as base64 text, as every call to the vault does.
func (c *Client) PostDataRawTransaction(signedPayload []byte, b64To []string) ([]byte, error) {
	buf := bytes.NewBuffer([]byte(base64.StdEncoding.EncodeToString(signedPayload)))
	req, err := http.NewRequest("POST", "http+unix://c/sendsignedtx", buf)
	if err != nil {
		return nil, err
	}

	req.Header.Set("c11n-to", strings.Join(b64To, ","))
	req.Header.Set("Content-Type", "application/octet-stream")
	res, err := c.httpClient.Do(req)

	if res != nil {
		defer res.Body.Close()
	}
	if err != nil {
		return nil, err
	}
	if res.StatusCode != 200 {
		return nil, fmt.Errorf("non-200 status code: %+v", res)
	}

	return ioutil.ReadAll(io.LimitReader(base64.NewDecoder(base64.StdEncoding, res.Body), 1024))
}

// MinRawVaultVersion is the first release of Smilo-blackbox which keeps the key of a raw transaction (/storeraw, then
// /sendsignedtx): the payload which the recipients get has the key which the transaction holds. An older vault makes it
// again with another key, so no party can read it.
const MinRawVaultVersion = "v2.0.2"

// Version asks the vault for its release ("v2.0.2").
func (c *Client) Version() (string, error) {
	res, err := c.httpClient.Get("http+unix://c/version")
	if res != nil {
		defer res.Body.Close()
	}
	if err != nil {
		return "", err
	}
	if res.StatusCode != 200 {
		return "", fmt.Errorf("non-200 status code: %+v", res)
	}
	body, err := ioutil.ReadAll(io.LimitReader(res.Body, 64))
	return strings.TrimSpace(string(body)), err
}

// versionAtLeast reports whether a release "vMAJOR.MINOR.PATCH" is not older than another one. A text which is not a release
// is older than every release.
func versionAtLeast(have, want string) bool {
	parse := func(v string) ([3]int, bool) {
		var n [3]int
		parts := strings.Split(strings.TrimPrefix(strings.TrimSpace(v), "v"), ".")
		if len(parts) != 3 {
			return n, false
		}
		for i, p := range parts {
			x, err := strconv.Atoi(p)
			if err != nil || x < 0 || p != strconv.Itoa(x) {
				return n, false // a sign, a space, a suffix ("-rc1"): not a release
			}
			n[i] = x
		}
		return n, true
	}
	h, ok := parse(have)
	if !ok {
		return false
	}
	w, _ := parse(want)
	for i := range h {
		if h[i] != w[i] {
			return h[i] > w[i]
		}
	}
	return true
}

// answeredError is a failure which the vault said itself: it was reached and it
// answered, with a status or with something which is not a payload.
type answeredError struct{ reason string }

func (e *answeredError) Error() string { return e.reason }

// MaxPayloadSize is the most bytes of a private payload (#294). The gas limit of a private transaction pays for what a party
// runs, and a payload which costs more than the limit leaves runs with no gas, but the transaction has only the hash, so
// without a limit a party would read a payload of any size from its vault for each transaction of a block. A node does not
// send a payload larger than this, and does not read one: it takes the answer for no payload. It is the size which the
// transaction pool takes for a public transaction. Every party has to have the same value, as it has the same gas rules.
const MaxPayloadSize = 128 * 1024

// ErrPayloadTooLarge is the refusal to send a payload of more than MaxPayloadSize bytes.
var ErrPayloadTooLarge = fmt.Errorf("the payload of a private transaction is larger than %d bytes", MaxPayloadSize)

// errPayloadTooLarge is what the vault holds for a hash, and a node does not read: an answer, as the others which are not
// a payload.
var errPayloadTooLarge = &answeredError{fmt.Sprintf("the payload is larger than %d bytes", MaxPayloadSize)}

// maxEncodedSize is the most bytes the answer of the vault for a payload of the
// largest size can have: its base64, with a line end (CRLF) after every 64
// characters, which is the shortest line of an encoder (MIME uses 76, PEM 64),
// and room for a last one and for white space.
func maxEncodedSize() int64 {
	n := int64(base64.StdEncoding.EncodedLen(MaxPayloadSize))
	return n + (n/64+1)*2 + 1024
}

// GetData asks the vault for the payload of a hash. An *answeredError is an
// answer of the vault; every other error means that no whole answer came.
func (c *Client) GetData(key []byte) ([]byte, error) {
	req, err := http.NewRequest("GET", "http+unix://c/receiveraw", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("c11n-key", base64.StdEncoding.EncodeToString(key))
	res, err := c.httpClient.Do(req)

	if res != nil {
		defer res.Body.Close()
	}
	if err != nil {
		return nil, err
	}
	if res.StatusCode != 200 {
		return nil, &answeredError{fmt.Sprintf("non-200 status code: %d", res.StatusCode)}
	}
	limit := maxEncodedSize()
	body, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, errPayloadTooLarge
	}
	payload, err := base64.StdEncoding.DecodeString(string(body))
	if err != nil {
		return nil, &answeredError{"the answer is not base64: " + err.Error()}
	}
	if len(payload) > MaxPayloadSize {
		return nil, errPayloadTooLarge
	}
	return payload, nil
}

func CreateClient(socketPath string) (*Client, error) {
	return &Client{
		httpClient: unixClient(socketPath),
	}, nil
}
