package types

// DiscInfo contains metadata about a music disc (e.g., album or CD).
type DiscInfo struct {
	ID           string
	Artist       string
	Title        string
	ReleaseDate  string
	Genre        string
	Tracks       []string
	CoverArtPath string
}
