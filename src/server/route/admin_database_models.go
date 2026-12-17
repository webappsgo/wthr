package route

type AdminDatabaseOptimizeResponse struct {
	Message   string `json:"message"`
	Operation string `json:"operation"`
}

type AdminDatabaseVacuumResponse struct {
	Status string `json:"status"`
	Task   string `json:"task"`
}
