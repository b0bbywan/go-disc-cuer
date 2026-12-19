package gnudb

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	neturl "net/url"
	"os"
	"strconv"
	"strings"

	"github.com/b0bbywan/go-disc-cuer/config"
	"github.com/b0bbywan/go-disc-cuer/types"
)

const (
	// Response keys for GNUDB
	keyTitle = "DTITLE="
	keyYear  = "DYEAR="
	keyGenre = "DGENRE="
	keyTrack = "TTITLE"
)

type gnuConfig struct {
	GnuHello  string
	GnudbURL  string
	UserAgent string
}

// newGnuConfig initializes the GNUDB configuration based on the provided application configuration.
//
// Parameters:
//   - cuerConfig: The Config instance containing application settings.
//
// Returns:
//   - *gnuConfig: A GNUDB-specific configuration instance.
//   - error: Any error encountered during initialization.
func newGnuConfig(cuerConfig *config.Config) (*gnuConfig, error) {
	if cuerConfig.GnuHelloEmail == "" {
		return nil, fmt.Errorf("gnuHelloEmail is required in config.yaml or via environment variable to use gnuDB")
	}
	hostname, err := os.Hostname()
	if err != nil {
		hostname = "unknown-host"
	}
	gnuHello := fmt.Sprintf("%s+%s+%s+%s", cuerConfig.GnuHelloEmail, hostname, cuerConfig.AppName, cuerConfig.AppVersion)
	gnudbURL := fmt.Sprintf("%s/~cddb/cddb.cgi", cuerConfig.GnuDbUrl)
	return &gnuConfig{
		GnuHello:  gnuHello,
		GnudbURL:  gnudbURL,
		UserAgent: cuerConfig.GetUserAgent(),
	}, nil
}

// FetchDiscInfo queries GNUDB to retrieve metadata about a disc.
//
// Both requests (query, then read) are bound to ctx, and each is limited to
// cuerConfig.GetHTTPTimeout(), response body included.
//
// Parameters:
//   - ctx: Cancels the requests; its error is returned, wrapped, when it does.
//   - cuerConfig: The Config instance containing GNUDB settings.
//   - gnuToc: The table of contents (TOC) of the disc.
//
// Returns:
//   - *types.DiscInfo: Metadata about the disc.
//   - error: Any error encountered during the operation.
func FetchDiscInfo(ctx context.Context, cuerConfig *config.Config, gnuToc string) (*types.DiscInfo, error) {
	gnuConfig, err := newGnuConfig(cuerConfig)
	if err != nil {
		return nil, fmt.Errorf("invalid GNUConfig: %w", err)
	}
	client := &http.Client{Timeout: cuerConfig.GetHTTPTimeout()}

	// First, query GNUDB for a match
	gnudbID, err := queryGNUDB(ctx, client, gnuConfig, gnuToc)
	if err != nil {
		return nil, fmt.Errorf("failed to query %s on gnuDB: %w", gnuToc, err)
	}
	// Fetch the full metadata from GNDB
	discInfo, err := fetchFullMetadata(ctx, client, gnuConfig, gnudbID)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch %s (%s) metadata on gnuDB: %w", gnudbID, gnuToc, err)
	}

	return discInfo, nil
}

// queryGNUDB performs the initial query to GNUDB to find a matching record for the given TOC.
//
// Parameters:
//   - ctx: Cancels the request.
//   - client (*http.Client): HTTP client for making requests.
//   - gnuConfig (*gnuConfig): The gnuConfig instance containing GNUDB settings.
//   - gnuToc (string): The disc's TOC, formatted for GNUDB queries.
//
// Returns:
//   - string: The GNUDB ID of the matching record.
//   - error: An error if the query fails, the response cannot be read, or no match is found.
func queryGNUDB(ctx context.Context, client *http.Client, gnuConfig *gnuConfig, gnuToc string) (string, error) {
	if gnuConfig == nil {
		return "", fmt.Errorf("failed to query gnudb: empty config")
	}
	queryURL := fmt.Sprintf("%s?cmd=cddb+query+%s&hello=%s&proto=6", gnuConfig.GnudbURL, gnuToc, gnuConfig.GnuHello)
	log.Printf("gnudb query: GET %s", redactHello(queryURL))
	resp, err := makeGnuRequest(ctx, client, gnuConfig.UserAgent, queryURL)
	if err != nil {
		return "", fmt.Errorf("failed GnuRequest (%s): %w", redactHello(queryURL), err)
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			log.Printf("gnudb: closing response body: %v", err)
		}
	}()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("failed to read response body: %w", err)
	}
	if !strings.Contains(string(body), "Found exact matches") {
		return "", fmt.Errorf("no exact match found in GNUDB: %s", string(body))
	}
	id, err := extractGnuDBID(string(body))
	if err != nil {
		return "", err
	}
	log.Printf("gnudb match: %s", id)
	return id, nil
}

// extractGnuDBID extracts the GNUDB ID from a successful query response.
//
// Parameters:
//   - response (string): The raw response string from the GNUDB query.
//
// Returns:
//   - string: The extracted GNUDB ID.
//   - error: An error if the response format is invalid.
func extractGnuDBID(response string) (string, error) {
	lines := strings.Split(response, "\n")
	if len(lines) < 2 {
		return "", fmt.Errorf("invalid GNUDB response format: %s", response)
	}
	return strings.Fields(lines[1])[1], nil
}

// fetchFullMetadata retrieves detailed disc metadata from GNUDB using the record's ID.
//
// Parameters:
//   - ctx: Cancels the request.
//   - client (*http.Client): HTTP client for making requests.
//   - gnuConfig (*gnuConfig): The gnuConfig instance containing GNUDB settings.
//   - gnudbID (string): The ID of the record in GNUDB.
//
// Returns:
//   - *types.DiscInfo: A struct containing the disc's metadata (artist, title, tracks, etc.).
//   - error: An error if the metadata cannot be retrieved or parsed.
func fetchFullMetadata(ctx context.Context, client *http.Client, gnuConfig *gnuConfig, gnudbID string) (*types.DiscInfo, error) {
	if gnuConfig == nil {
		return nil, fmt.Errorf("failed to fetch gnudb metadata: empty config")
	}
	readURL := fmt.Sprintf("%s?cmd=cddb+read+data+%s&hello=%s&proto=6", gnuConfig.GnudbURL, gnudbID, gnuConfig.GnuHello)
	log.Printf("gnudb read: GET %s", redactHello(readURL))
	resp, err := makeGnuRequest(ctx, client, gnuConfig.UserAgent, readURL)
	if err != nil {
		return nil, fmt.Errorf("failed GnuRequest (%s): %w", redactHello(readURL), err)
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			log.Printf("gnudb: closing response body: %v", err)
		}
	}()

	return parseGNUDBResponse(resp.Body)
}

// parseGNUDBResponse parses the response from a detailed metadata request to GNUDB.
//
// Parameters:
//   - body (io.Reader): The response body from the GNUDB read command.
//
// Returns:
//   - *types.DiscInfo: A struct containing the parsed disc metadata.
//   - error: An error if parsing fails or if required fields (e.g., title) are missing.
func parseGNUDBResponse(body io.Reader) (*types.DiscInfo, error) {
	scanner := bufio.NewScanner(body)
	discInfo := &types.DiscInfo{}
	titles := make(map[int]string)
	maxIndex := -1

	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case strings.HasPrefix(line, keyTitle):
			titleLine := strings.TrimPrefix(line, keyTitle)
			parts := strings.SplitN(titleLine, " / ", 2)
			if len(parts) == 2 {
				discInfo.Artist, discInfo.Title = parts[0], parts[1]
			}
		case strings.HasPrefix(line, keyYear):
			discInfo.ReleaseDate = strings.TrimPrefix(line, keyYear)
		case strings.HasPrefix(line, keyGenre):
			discInfo.Genre = strings.TrimPrefix(line, keyGenre)
		case strings.HasPrefix(line, keyTrack):
			index, value, ok := parseTrackLine(line)
			if !ok {
				continue
			}
			// GNUDB wraps long titles onto several lines that share the same
			// TTITLE index; concatenate them instead of emitting extra tracks.
			titles[index] += value
			if index > maxIndex {
				maxIndex = index
			}
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("failed to scan body: %w", err)
	}

	if discInfo.Title == "" {
		return nil, fmt.Errorf("error: no valid title in GNUDB data")
	}

	discInfo.Tracks = make([]string, maxIndex+1)
	for i := 0; i <= maxIndex; i++ {
		discInfo.Tracks[i] = titles[i]
	}

	return discInfo, nil
}

// parseTrackLine splits a "TTITLE<n>=value" line into its index and value,
// reporting false for a line that does not carry a numeric track index.
func parseTrackLine(line string) (int, string, bool) {
	rest := strings.TrimPrefix(line, keyTrack)
	eq := strings.IndexByte(rest, '=')
	if eq < 1 {
		return 0, "", false
	}
	index, err := strconv.Atoi(rest[:eq])
	if err != nil {
		return 0, "", false
	}
	return index, rest[eq+1:], true
}

// redactHello hides the hello parameter, which carries the user's email, before
// a GNUDB URL is logged or wrapped into an error.
func redactHello(url string) string {
	const key = "hello="
	start := strings.Index(url, key)
	if start < 0 {
		return url
	}
	valStart := start + len(key)
	if end := strings.IndexByte(url[valStart:], '&'); end >= 0 {
		return url[:valStart] + "***" + url[valStart+end:]
	}
	return url[:valStart] + "***"
}

// makeGnuRequest performs an HTTP GET request with the given User-Agent header.
//
// Parameters:
//   - ctx: Cancels the request.
//   - client (*http.Client): HTTP client for making requests.
//   - userAgent (string): The User-Agent header.
//   - url (string): The URL to send the GET request to.
//
// Returns:
//   - *http.Response: The HTTP response object.
//   - error: An error if the request fails.
func makeGnuRequest(ctx context.Context, client *http.Client, userAgent, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)

	resp, err := client.Do(req)
	// A transport error (timeout, cancellation, DNS) quotes the full URL,
	// hello email included: redact it before the error travels further.
	var urlErr *neturl.Error
	if errors.As(err, &urlErr) {
		urlErr.URL = redactHello(urlErr.URL)
	}
	return resp, err
}
