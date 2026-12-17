package route

// PublicBlocklistResponse describes reserved usernames without exposing
// internal network or content blocklists.
type PublicBlocklistResponse struct {
	Blocklist []string `json:"blocklist"`
	Count     int      `json:"count"`
	Public    bool     `json:"public"`
	Note      string   `json:"note"`
}
