package route

import "time"

type WeatherLocation struct {
	Name        string  `json:"name"`
	ShortName   string  `json:"shortName"`
	FullName    string  `json:"fullName"`
	Country     string  `json:"country"`
	CountryCode string  `json:"countryCode"`
	Latitude    float64 `json:"latitude"`
	Longitude   float64 `json:"longitude"`
	Timezone    string  `json:"timezone"`
}

type WeatherMeta struct {
	Source     string `json:"source"`
	Timestamp  string `json:"timestamp"`
	APIVersion string `json:"api_version"`
	Units      string `json:"units,omitempty"`
}

type CurrentConditions struct {
	Temperature   float64 `json:"temperature"`
	FeelsLike     float64 `json:"feelsLike"`
	Humidity      int     `json:"humidity"`
	Pressure      float64 `json:"pressure"`
	WindSpeed     float64 `json:"windSpeed"`
	WindDirection int     `json:"windDirection"`
	WindGusts     float64 `json:"windGusts"`
	Precipitation float64 `json:"precipitation"`
	CloudCover    int     `json:"cloudCover"`
	WeatherCode   int     `json:"weatherCode"`
	Description   string  `json:"description"`
	Icon          string  `json:"icon"`
	IsDay         int     `json:"isDay"`
	Time          string  `json:"time"`
	Timezone      string  `json:"timezone"`
}

type TemperatureRange struct {
	Min float64 `json:"min"`
	Max float64 `json:"max"`
}

type PrecipitationSummary struct {
	Sum         float64  `json:"sum"`
	Hours       *float64 `json:"hours,omitempty"`
	Probability int      `json:"probability"`
}

type WindSummary struct {
	SpeedMax  float64 `json:"speedMax"`
	GustsMax  float64 `json:"gustsMax"`
	Direction int     `json:"direction"`
}

type WeatherForecastDay struct {
	Date           string                `json:"date"`
	WeatherCode    int                   `json:"weatherCode"`
	Description    string                `json:"description"`
	Icon           string                `json:"icon"`
	Temperature    TemperatureRange      `json:"temperature"`
	FeelsLike      TemperatureRange      `json:"feelsLike"`
	Precipitation  PrecipitationSummary  `json:"precipitation"`
	Wind           WindSummary           `json:"wind"`
	SolarRadiation float64               `json:"solarRadiation"`
	Hourly         []WeatherForecastHour `json:"hourly"`
}

type WeatherForecastHour struct {
	Time                     string  `json:"time"`
	Temperature              float64 `json:"temperature"`
	FeelsLike                float64 `json:"feelsLike"`
	Humidity                 int     `json:"humidity"`
	Precipitation            float64 `json:"precipitation"`
	PrecipitationProbability int     `json:"precipitationProbability"`
	WeatherCode              int     `json:"weatherCode"`
	CloudCover               int     `json:"cloudCover"`
	WindSpeed                float64 `json:"windSpeed"`
	WindDirection            int     `json:"windDirection"`
	WindGusts                float64 `json:"windGusts"`
	Visibility               float64 `json:"visibility"`
	UVIndex                  float64 `json:"uvIndex"`
	Description              string  `json:"description,omitempty"`
	Icon                     string  `json:"icon,omitempty"`
}

type AirQualityHour struct {
	Time  string  `json:"time"`
	AQI   float64 `json:"aqi"`
	PM2_5 float64 `json:"pm2_5"`
	PM10  float64 `json:"pm10"`
	Ozone float64 `json:"ozone"`
	NO2   float64 `json:"nitrogenDioxide"`
	SO2   float64 `json:"sulphurDioxide"`
	CO    float64 `json:"carbonMonoxide"`
}

type AirQuality struct {
	Time     string           `json:"time"`
	AQI      float64          `json:"aqi"`
	Category string           `json:"category"`
	PM2_5    float64          `json:"pm2_5"`
	PM10     float64          `json:"pm10"`
	Ozone    float64          `json:"ozone"`
	NO2      float64          `json:"nitrogenDioxide"`
	SO2      float64          `json:"sulphurDioxide"`
	CO       float64          `json:"carbonMonoxide"`
	Hourly   []AirQualityHour `json:"hourly"`
	Timezone string           `json:"timezone"`
}

type WeatherResponse struct {
	Location   WeatherLocation     `json:"location"`
	Current    CurrentConditions   `json:"current"`
	Meta       WeatherMeta         `json:"meta"`
	AirQuality *AirQuality         `json:"airQuality,omitempty"`
	Today      *WeatherForecastDay `json:"today,omitempty"`
}

type ForecastResponse struct {
	Location   WeatherLocation `json:"location"`
	Forecast   ForecastDays    `json:"forecast"`
	AirQuality *AirQuality     `json:"airQuality"`
	Meta       WeatherMeta     `json:"meta"`
}

type ForecastDays struct {
	Days []WeatherForecastDay `json:"days"`
}

type LocationSearchResult struct {
	Latitude    float64 `json:"latitude"`
	Longitude   float64 `json:"longitude"`
	Name        string  `json:"name"`
	Country     string  `json:"country"`
	CountryCode string  `json:"countryCode"`
	Timezone    string  `json:"timezone"`
	Admin1      string  `json:"admin1,omitempty"`
	Admin2      string  `json:"admin2,omitempty"`
	Population  int     `json:"population,omitempty"`
	FullName    string  `json:"fullName"`
	ShortName   string  `json:"shortName"`
}

type LocationsSearchResponse struct {
	Query   string                 `json:"query"`
	Results []LocationSearchResult `json:"results"`
	Meta    WeatherMeta            `json:"meta"`
}

type IPHeaders struct {
	XForwardedFor  string `json:"x-forwarded-for"`
	XRealIP        string `json:"x-real-ip"`
	CFConnectingIP string `json:"cf-connecting-ip"`
}

type IPResponse struct {
	IP        string    `json:"ip"`
	Timestamp string    `json:"timestamp"`
	Headers   IPHeaders `json:"headers"`
}

type APIEndpointDocs struct {
	Weather   map[string]string `json:"weather"`
	Forecasts map[string]string `json:"forecasts"`
	Locations map[string]string `json:"locations"`
	Utility   map[string]string `json:"utility"`
}

type APIDocsResponse struct {
	Service     string            `json:"service"`
	Version     string            `json:"version"`
	Description string            `json:"description"`
	BaseURL     string            `json:"base_url"`
	Endpoints   APIEndpointDocs   `json:"endpoints"`
	Parameters  map[string]string `json:"parameters"`
	Examples    []string          `json:"examples"`
}

type HistoricalDay struct {
	Date                  string  `json:"date"`
	Year                  int     `json:"year"`
	Month                 int     `json:"month"`
	Day                   int     `json:"day"`
	WeatherCode           int     `json:"weatherCode"`
	TempMax               float64 `json:"tempMax"`
	TempMin               float64 `json:"tempMin"`
	TempAvg               float64 `json:"tempAvg"`
	ApparentTempMax       float64 `json:"apparentTempMax"`
	ApparentTempMin       float64 `json:"apparentTempMin"`
	Precipitation         float64 `json:"precipitation"`
	Rain                  float64 `json:"rain"`
	Snowfall              float64 `json:"snowfall"`
	SnowDepth             float64 `json:"snowDepth"`
	PrecipitationHours    float64 `json:"precipitationHours"`
	WindSpeedMax          float64 `json:"windSpeedMax"`
	WindGustsMax          float64 `json:"windGustsMax"`
	WindDirection         int     `json:"windDirection"`
	SunshineDuration      float64 `json:"sunshineDuration"`
	DaylightDuration      float64 `json:"daylightDuration"`
	PressureMean          float64 `json:"pressureMean"`
	HumidityMean          int     `json:"humidityMean"`
	CloudCoverMean        int     `json:"cloudCoverMean"`
	SolarRadiation        float64 `json:"solarRadiation"`
	ET0Evapotranspiration float64 `json:"et0Evapotranspiration"`
}

type HistoricalWeather struct {
	Date      string               `json:"date"`
	Month     int                  `json:"month"`
	Day       int                  `json:"day"`
	StartYear int                  `json:"startYear"`
	Years     []HistoricalDay      `json:"years"`
	Location  LocationSearchResult `json:"location"`
	Stats     HistoricalStats      `json:"stats"`
}

type HistoricalStats struct {
	WarmestYear      int     `json:"warmestYear"`
	ColdestYear      int     `json:"coldestYear"`
	WettestYear      int     `json:"wettestYear"`
	DriestYear       int     `json:"driestYear"`
	AvgTempMax       float64 `json:"avgTempMax"`
	AvgTempMin       float64 `json:"avgTempMin"`
	AvgPrecipitation float64 `json:"avgPrecipitation"`
	MaxTempEver      float64 `json:"maxTempEver"`
	MinTempEver      float64 `json:"minTempEver"`
	MaxPrecipitation float64 `json:"maxPrecipitation"`
	TotalYears       int     `json:"totalYears"`
}

type HistoricalResponse struct {
	Historical HistoricalWeather     `json:"historical"`
	Location   HistoricalCoordinates `json:"location"`
}

type HistoricalCoordinates struct {
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
}

type Earthquake struct {
	ID            string    `json:"id"`
	Magnitude     float64   `json:"magnitude"`
	Place         string    `json:"place"`
	Time          time.Time `json:"time"`
	Latitude      float64   `json:"latitude"`
	Longitude     float64   `json:"longitude"`
	Depth         float64   `json:"depth"`
	Type          string    `json:"type"`
	URL           string    `json:"url"`
	Tsunami       int       `json:"tsunami"`
	Status        string    `json:"status"`
	Alert         string    `json:"alert,omitempty"`
	Felt          *int      `json:"felt,omitempty"`
	CDI           *float64  `json:"cdi,omitempty"`
	MMI           *float64  `json:"mmi,omitempty"`
	MagnitudeType string    `json:"magnitudeType"`
	Network       string    `json:"network"`
	UpdatedTime   time.Time `json:"updated"`
	Distance      float64   `json:"distance,omitempty"`
	DistanceFmt   string    `json:"distanceFmt,omitempty"`
}

type EarthquakeMetadata struct {
	Generated int64  `json:"generated"`
	URL       string `json:"url"`
	Title     string `json:"title"`
	Count     int    `json:"count"`
	Status    int    `json:"status"`
	API       string `json:"api"`
}

type EarthquakeCollection struct {
	Earthquakes []Earthquake       `json:"earthquakes"`
	Metadata    EarthquakeMetadata `json:"metadata"`
}

type EarthquakeResponse struct {
	OK         bool       `json:"ok"`
	Earthquake Earthquake `json:"earthquake"`
}

type SevereWeatherAlert struct {
	ID            string              `json:"id"`
	Country       string              `json:"country,omitempty"`
	Event         string              `json:"event"`
	Headline      string              `json:"headline"`
	Description   string              `json:"description"`
	Severity      string              `json:"severity"`
	Urgency       string              `json:"urgency"`
	Status        string              `json:"status"`
	MessageType   string              `json:"messageType"`
	Category      string              `json:"category"`
	AreaDesc      string              `json:"areaDesc"`
	Sent          string              `json:"sent"`
	Effective     string              `json:"effective"`
	Expires       string              `json:"expires"`
	SenderName    string              `json:"senderName"`
	Instruction   string              `json:"instruction"`
	Response      string              `json:"response"`
	Parameters    map[string][]string `json:"parameters"`
	Geometry      *GeoJSONGeometry    `json:"geometry,omitempty"`
	DistanceMiles float64             `json:"distanceMiles,omitempty"`
}

type SevereWeatherData struct {
	Hurricanes      []HurricaneStorm     `json:"hurricanes"`
	TornadoWarnings []SevereWeatherAlert `json:"tornadoWarnings"`
	SevereStorms    []SevereWeatherAlert `json:"severeStorms"`
	WinterStorms    []SevereWeatherAlert `json:"winterStorms"`
	FloodWarnings   []SevereWeatherAlert `json:"floodWarnings"`
	OtherAlerts     []SevereWeatherAlert `json:"otherAlerts"`
	LastUpdate      string               `json:"lastUpdate"`
}

type HurricaneData struct {
	ActiveStorms []HurricaneStorm `json:"activeStorms"`
}

type HurricaneStorm struct {
	ID               string  `json:"id"`
	BinNumber        int     `json:"binNumber"`
	Name             string  `json:"name"`
	Classification   string  `json:"classification"`
	Intensity        string  `json:"intensity"`
	Pressure         int     `json:"pressure"`
	WindSpeed        int     `json:"windSpeed"`
	MovementSpeed    int     `json:"movementSpeed"`
	MovementDir      string  `json:"movementDir"`
	Latitude         float64 `json:"latitude"`
	Longitude        float64 `json:"longitude"`
	LastUpdate       string  `json:"lastUpdate"`
	Basin            string  `json:"basin"`
	DistanceMiles    float64 `json:"distanceMiles,omitempty"`
	PublicAdvisory   string  `json:"publicAdvisory,omitempty"`
	ForecastAdvisory string  `json:"forecastAdvisory,omitempty"`
	DiscussionLink   string  `json:"discussionLink,omitempty"`
}

type SevereWeatherAlertResponse struct {
	OK    bool               `json:"ok"`
	Alert SevereWeatherAlert `json:"alert"`
}

type LocationResult struct {
	Name      string  `json:"name"`
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
	Country   string  `json:"country"`
	Admin1    string  `json:"admin1"`
	Timezone  string  `json:"timezone"`
	Display   string  `json:"display,omitempty"`
}

type LocationLookupResponse struct {
	Name      string  `json:"name"`
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
	Timezone  string  `json:"timezone"`
	Country   string  `json:"country"`
	Admin1    string  `json:"admin1"`
}

type MoonLocation struct {
	Name        string  `json:"name"`
	ShortName   string  `json:"shortName"`
	FullName    string  `json:"fullName,omitempty"`
	Latitude    float64 `json:"latitude"`
	Longitude   float64 `json:"longitude"`
	Timezone    string  `json:"timezone,omitempty"`
	Country     string  `json:"country,omitempty"`
	CountryCode string  `json:"countryCode,omitempty"`
}

type MoonPhase struct {
	Phase        string  `json:"phase"`
	Illumination float64 `json:"illumination"`
	Icon         string  `json:"icon"`
	Age          float64 `json:"age"`
	Rise         string  `json:"rise"`
	Set          string  `json:"set"`
	NextNewMoon  string  `json:"nextNewMoon,omitempty"`
	NextFullMoon string  `json:"nextFullMoon,omitempty"`
	DistanceKM   float64 `json:"distance_km,omitempty"`
	AngularSize  float64 `json:"angular_size,omitempty"`
}

type SunTimes struct {
	Sunrise   *string `json:"sunrise"`
	Sunset    *string `json:"sunset"`
	SolarNoon string  `json:"solarNoon"`
	DayLength string  `json:"dayLength"`
	Note      string  `json:"note,omitempty"`
}

type MoonResponse struct {
	Location MoonLocation `json:"location"`
	Moon     MoonPhase    `json:"moon"`
	Sun      SunTimes     `json:"sun"`
}

type MoonCalendarDay struct {
	Date         string  `json:"date"`
	Phase        string  `json:"phase"`
	Illumination float64 `json:"illumination"`
	Icon         string  `json:"icon"`
	Age          float64 `json:"age"`
}

type MoonCalendar struct {
	Year  int               `json:"year"`
	Month int               `json:"month"`
	Days  []MoonCalendarDay `json:"days"`
}

type MoonCalendarResponse struct {
	OK       bool         `json:"ok"`
	Location MoonLocation `json:"location"`
	Calendar MoonCalendar `json:"calendar"`
}

type SunResponse struct {
	OK       bool         `json:"ok"`
	Location MoonLocation `json:"location"`
	Date     string       `json:"date"`
	Sun      SunTimes     `json:"sun"`
}
