package cmd

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
)

// Specialized searches with structured live results: places, shopping, flights
// and hotels.

// locationFlags say where to look: a named place in a country, or coordinates.
type locationFlags struct {
	near     string
	country  string
	lat, lng float64
}

func (l *locationFlags) register(cmd *cobra.Command) {
	fl := cmd.Flags()
	fl.StringVar(&l.near, "near", "", "city, neighborhood, address, postal code or landmark (needs --country)")
	fl.StringVar(&l.country, "country", "", "two-letter country code of --near, e.g. PL")
	fl.Float64Var(&l.lat, "lat", 0, "latitude, instead of --near (needs --lng)")
	fl.Float64Var(&l.lng, "lng", 0, "longitude, instead of --near (needs --lat)")
}

func (l *locationFlags) build(cmd *cobra.Command) (map[string]any, error) {
	lat, lng := cmd.Flags().Changed("lat"), cmd.Flags().Changed("lng")
	named := l.near != "" || l.country != ""
	switch {
	case named && (lat || lng):
		return nil, fmt.Errorf("give --near with --country, or --lat with --lng, not both")
	case l.near != "" && l.country != "":
		return map[string]any{"near": l.near, "country_code": strings.ToUpper(l.country)}, nil
	case lat && lng:
		return map[string]any{"latitude": l.lat, "longitude": l.lng}, nil
	}
	return nil, fmt.Errorf("say where: --near \"Warsaw\" --country PL, or --lat and --lng")
}

// setIf copies a flag into the body only when the user gave it, so the API
// keeps its own defaults.
func setIf(cmd *cobra.Command, body map[string]any, flag, key string, v any) {
	if cmd.Flags().Changed(flag) {
		body[key] = v
	}
}

func joinNonEmpty(parts ...string) string {
	var out []string
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, " · ")
}

// runVertical posts the search and prints results: line renders one Markdown
// entry, cols are the columns of the tabular formats.
func runVertical(cmd *cobra.Command, path string, body map[string]any, num int, line func(map[string]any) string, cols []string) error {
	if num > 0 {
		adv, _ := body["advanced_settings"].(map[string]any)
		if adv == nil {
			adv = map[string]any{}
			body["advanced_settings"] = adv
		}
		adv["max_results"] = num
	}
	ctx, cancel := reqCtx(cmd)
	defer cancel()
	raw, err := cli.Post(ctx, path, body)
	if err != nil {
		return err
	}
	v, err := decodeObject(raw)
	if err != nil {
		return err
	}
	warnings(v)
	if format() == "json" && len(fieldsFlag) == 0 {
		return writeJSON(stdout, v)
	}
	rows := objects(v["results"])
	if format() != "md" || len(fieldsFlag) > 0 {
		return emitRows(rows, cols)
	}
	if len(rows) == 0 {
		fmt.Fprintln(stdout, "_No results._")
	}
	for i, r := range rows {
		fmt.Fprintf(stdout, "%d. %s\n", i+1, line(r))
	}
	usageFooter(v)
	return nil
}

func money(r map[string]any, key, currency string) string {
	p := str(r, key)
	if p == "" {
		return ""
	}
	if c := str(r, "currency"); c != "" {
		currency = c
	}
	return p + " " + currency
}

var (
	placesLoc    locationFlags
	placesRadius float64
	placesOpen   bool
	placesMode   string
	placesNum    int

	shopQueries   []string
	shopMin       float64
	shopMax       float64
	shopCondition string
	shopCountry   string
	shopNum       int

	flightDepart   string
	flightReturn   string
	flightAdults   int
	flightChildren int
	flightCabin    string
	flightStops    int
	flightMax      int
	flightCurrency string
	flightAirlines []string
	flightExclude  []string
	flightSort     string
	flightNum      int

	hotelLoc       locationFlags
	hotelIn        string
	hotelOut       string
	hotelAdults    int
	hotelChildAges []int
	hotelRooms     int
	hotelTypes     []string
	hotelMin       float64
	hotelMax       float64
	hotelRating    float64
	hotelClasses   []int
	hotelFree      bool
	hotelCurrency  string
	hotelSort      string
	hotelNum       int
)

func placeLine(r map[string]any) string {
	open := ""
	switch str(r, "open_now") {
	case "true":
		open = "open now"
	case "false":
		open = "closed now"
	}
	dist := ""
	if d := str(r, "distance_km"); d != "" {
		dist = d + " km"
	}
	price := ""
	if p := str(r, "price_level"); p != "" {
		price = "price " + p + "/4"
	}
	s := "**" + oneLine(str(r, "name")) + "**"
	if m := joinNonEmpty(str(r, "rating"), price, dist, open); m != "" {
		s += " — " + m
	}
	if m := joinNonEmpty(str(r, "address"), str(r, "phone")); m != "" {
		s += "\n   " + m
	}
	if d := oneLine(str(r, "description")); d != "" {
		s += "\n   " + truncate(d, 200)
	}
	if u := str(r, "url"); u != "" {
		s += "\n   " + u
	}
	return s
}

var placesCmd = &cobra.Command{
	Use:   "places <query>",
	Short: "Find restaurants, shops, museums and other places near a location",
	Example: `  para places "ramen" --near Warsaw --country PL --open-now
  para places "24 hour pharmacy" --lat 50.4501 --lng 30.5234 --radius 3 --mode fast`,
	Args: cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		q, err := readArg(strings.Join(args, " "))
		if err != nil {
			return err
		}
		loc, err := placesLoc.build(cmd)
		if err != nil {
			return err
		}
		body := map[string]any{"query": q, "location": loc}
		setIf(cmd, body, "radius", "max_distance_km", placesRadius)
		setIf(cmd, body, "open-now", "open_now", placesOpen)
		setIf(cmd, body, "mode", "mode", placesMode)
		return runVertical(cmd, "/v1/places/search", body, placesNum, placeLine,
			[]string{"name", "rating", "distance_km", "open_now", "address", "phone", "url"})
	},
}

func productLine(r map[string]any) string {
	price := money(r, "price", "")
	if was := str(r, "original_price"); was != "" && was != str(r, "price") {
		price += " (was " + was + ")"
	}
	rating := ""
	if v := str(r, "rating"); v != "" {
		rating = v + "/5"
		if n := str(r, "review_count"); n != "" {
			rating += " from " + n
		}
	}
	s := "**" + oneLine(str(r, "title")) + "**"
	if m := joinNonEmpty(price, str(r, "merchant"), str(r, "condition"), str(r, "availability"), rating); m != "" {
		s += " — " + m
	}
	s += "\n   " + str(r, "url")
	for _, o := range objects(r["offers"]) {
		s += "\n   also: " + joinNonEmpty(money(o, "price", ""), str(o, "merchant"), str(o, "url"))
	}
	return s
}

var shoppingCmd = &cobra.Command{
	Use:   "shopping [objective]",
	Short: "Find products to buy, with store, price and availability",
	Example: `  para shopping -q "Sony WH-1000XM6" --country PL -n 5
  para shopping "quiet mechanical keyboard for an office" -q "silent mechanical keyboard" --max-price 150`,
	Args: cobra.ArbitraryArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		objective, err := readArg(strings.Join(args, " "))
		if err != nil {
			return err
		}
		qs := queriesFor(objective, shopQueries)
		if len(qs) == 0 {
			return fmt.Errorf("give an objective or at least one -q query")
		}
		body := map[string]any{"search_queries": qs}
		if objective != "" {
			body["objective"] = objective
		}
		setIf(cmd, body, "min-price", "min_price", shopMin)
		setIf(cmd, body, "max-price", "max_price", shopMax)
		setIf(cmd, body, "condition", "condition", shopCondition)
		if shopCountry != "" {
			body["advanced_settings"] = map[string]any{"location": strings.ToLower(shopCountry)}
		}
		return runVertical(cmd, "/v1/shopping/search", body, shopNum, productLine,
			[]string{"title", "price", "currency", "merchant", "condition", "availability", "url"})
	},
}

func hoursMinutes(r map[string]any) string {
	var m int
	if _, err := fmt.Sscan(str(r, "duration_minutes"), &m); err != nil {
		return ""
	}
	return fmt.Sprintf("%dh%02dm", m/60, m%60)
}

func legLine(l map[string]any) string {
	var nums, via []string
	for _, s := range objects(l["segments"]) {
		nums = append(nums, str(s, "flight_number"))
	}
	for _, s := range objects(l["layovers"]) {
		via = append(via, str(s, "airport"))
	}
	stops := "nonstop"
	if n := str(l, "stops"); n != "0" {
		stops = n + " stop"
		if n != "1" {
			stops += "s"
		}
		if len(via) > 0 {
			stops += " via " + strings.Join(via, ", ")
		}
	}
	return joinNonEmpty(strings.Join(nums, " + "),
		fmt.Sprintf("%s %s → %s %s", str(l, "departure_airport"), str(l, "departure_time"), str(l, "arrival_airport"), str(l, "arrival_time")),
		hoursMinutes(l), stops)
}

func flightLine(r map[string]any) string {
	price := money(r, "price", strings.ToUpper(flightCurrency))
	if price == "" {
		price = "price unknown"
	}
	out, _ := r["outbound"].(map[string]any)
	s := "**" + price + "** — " + legLine(out)
	if in, ok := r["inbound"].(map[string]any); ok {
		s += "\n   back: " + legLine(in)
	}
	return s + "\n   " + str(r, "url")
}

var flightsCmd = &cobra.Command{
	Use:   "flights <from> <to>",
	Short: "Find flights between two airport or metro codes",
	Example: `  para flights WAW LIS --depart 2027-02-10 --return 2027-02-17 --max-stops 0
  para flights NYC LON --depart 2027-03-01 --sort price --currency EUR -n 5`,
	Args: cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		if !dateOnly(flightDepart) || (flightReturn != "" && !dateOnly(flightReturn)) {
			return fmt.Errorf("--depart (required) and --return want YYYY-MM-DD")
		}
		if len(flightAirlines) > 0 && len(flightExclude) > 0 {
			return fmt.Errorf("--airline and --exclude-airline are mutually exclusive")
		}
		body := map[string]any{
			"origin": strings.ToUpper(args[0]), "destination": strings.ToUpper(args[1]),
			"departure_date": flightDepart, "currency": strings.ToUpper(flightCurrency),
		}
		setIf(cmd, body, "return", "return_date", flightReturn)
		setIf(cmd, body, "adults", "adults", flightAdults)
		setIf(cmd, body, "children", "children", flightChildren)
		setIf(cmd, body, "cabin", "cabin", flightCabin)
		setIf(cmd, body, "max-stops", "max_stops", flightStops)
		setIf(cmd, body, "max-price", "max_price", flightMax)
		setIf(cmd, body, "airline", "include_airlines", flightAirlines)
		setIf(cmd, body, "exclude-airline", "exclude_airlines", flightExclude)
		setIf(cmd, body, "sort", "sort", flightSort)
		return runVertical(cmd, "/v1/flights/search", body, flightNum, flightLine,
			[]string{"price", "outbound.departure_time", "outbound.arrival_time", "outbound.stops", "outbound.duration_minutes", "inbound.departure_time", "inbound.arrival_time", "inbound.stops", "url"})
	},
}

func hotelLine(r map[string]any) string {
	night, total := money(r, "price_per_night", ""), money(r, "total_price", "")
	if night != "" {
		night += "/night"
	}
	if total != "" {
		total += " total"
	}
	stars := ""
	if c := str(r, "hotel_class"); c != "" {
		stars = c + "-star"
	}
	free := ""
	if str(r, "free_cancellation") == "true" {
		free = "free cancellation"
	}
	s := "**" + oneLine(str(r, "name")) + "**"
	if m := joinNonEmpty(night, total, stars, str(r, "rating"), str(r, "property_type"), free); m != "" {
		s += " — " + m
	}
	if a := str(r, "address"); a != "" {
		s += "\n   " + a
	}
	return s + "\n   " + str(r, "url")
}

var hotelsCmd = &cobra.Command{
	Use:   "hotels",
	Short: "Find hotels and vacation rentals for given dates",
	Example: `  para hotels --near Lisbon --country PT --check-in 2027-02-10 --check-out 2027-02-12
  para hotels --near "Alfama, Lisbon" --country PT --check-in 2027-02-10 --check-out 2027-02-12 --type hotel --max-price 150 --free-cancellation`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if !dateOnly(hotelIn) || !dateOnly(hotelOut) {
			return fmt.Errorf("--check-in and --check-out are required, as YYYY-MM-DD")
		}
		loc, err := hotelLoc.build(cmd)
		if err != nil {
			return err
		}
		body := map[string]any{"location": loc, "check_in_date": hotelIn, "check_out_date": hotelOut}
		setIf(cmd, body, "adults", "adults", hotelAdults)
		setIf(cmd, body, "child-age", "children_ages", hotelChildAges)
		setIf(cmd, body, "rooms", "rooms", hotelRooms)
		setIf(cmd, body, "type", "property_types", hotelTypes)
		setIf(cmd, body, "min-price", "min_price", hotelMin)
		setIf(cmd, body, "max-price", "max_price", hotelMax)
		setIf(cmd, body, "min-rating", "min_rating", hotelRating)
		setIf(cmd, body, "class", "hotel_classes", hotelClasses)
		setIf(cmd, body, "free-cancellation", "free_cancellation", hotelFree)
		setIf(cmd, body, "currency", "currency", strings.ToUpper(hotelCurrency))
		setIf(cmd, body, "sort", "sort", hotelSort)
		return runVertical(cmd, "/v1/hotels/search", body, hotelNum, hotelLine,
			[]string{"name", "price_per_night", "total_price", "currency", "hotel_class", "rating", "address", "url"})
	},
}

func init() {
	placesLoc.register(placesCmd)
	fl := placesCmd.Flags()
	fl.Float64Var(&placesRadius, "radius", 0, "only within this many km (default: the size of --near, else 25)")
	fl.BoolVar(&placesOpen, "open-now", false, "only places open now")
	fl.StringVar(&placesMode, "mode", "", "fast (<1s) or advanced (default, 3-5s, more complete)")
	fl.IntVarP(&placesNum, "num", "n", 0, "max results (up to 20)")

	fl = shoppingCmd.Flags()
	fl.StringArrayVarP(&shopQueries, "query", "q", nil, "product query: a model name, or a type with attributes (repeat, up to 5)")
	fl.Float64Var(&shopMin, "min-price", 0, "lowest price, in the market's currency")
	fl.Float64Var(&shopMax, "max-price", 0, "highest price, in the market's currency")
	fl.StringVar(&shopCondition, "condition", "", "new (default), used, refurbished or any")
	fl.StringVar(&shopCountry, "country", "", "two-letter code of the market: stores and currency (default US)")
	fl.IntVarP(&shopNum, "num", "n", 0, "max results (default 20, up to 40)")

	fl = flightsCmd.Flags()
	fl.StringVar(&flightDepart, "depart", "", "outbound date, YYYY-MM-DD (required)")
	fl.StringVar(&flightReturn, "return", "", "return date, YYYY-MM-DD (round trip on one airline)")
	fl.IntVar(&flightAdults, "adults", 1, "adult travelers")
	fl.IntVar(&flightChildren, "children", 0, "child travelers")
	fl.StringVar(&flightCabin, "cabin", "", "economy (default), premium_economy, business or first")
	fl.IntVar(&flightStops, "max-stops", 0, "0 for nonstop only, at most 2 (default: any)")
	fl.IntVar(&flightMax, "max-price", 0, "highest total for all travelers")
	fl.StringVar(&flightCurrency, "currency", "USD", "currency of prices")
	fl.StringSliceVar(&flightAirlines, "airline", nil, "only these airline codes (repeat or comma-separate)")
	fl.StringSliceVar(&flightExclude, "exclude-airline", nil, "never these airline codes")
	fl.StringVar(&flightSort, "sort", "", "best (default), price, duration, departure_time or arrival_time")
	fl.IntVarP(&flightNum, "num", "n", 0, "max results (up to 20)")

	hotelLoc.register(hotelsCmd)
	fl = hotelsCmd.Flags()
	fl.StringVar(&hotelIn, "check-in", "", "check-in date, YYYY-MM-DD (required)")
	fl.StringVar(&hotelOut, "check-out", "", "check-out date, YYYY-MM-DD (required, at most 30 nights)")
	fl.IntVar(&hotelAdults, "adults", 2, "adult guests")
	fl.IntSliceVar(&hotelChildAges, "child-age", nil, "age of each child, 0-17 (repeat or comma-separate)")
	fl.IntVar(&hotelRooms, "rooms", 1, "rooms to book")
	fl.StringSliceVar(&hotelTypes, "type", nil, "hotel and/or vacation_rental (default both)")
	fl.Float64Var(&hotelMin, "min-price", 0, "lowest nightly price, before taxes")
	fl.Float64Var(&hotelMax, "max-price", 0, "highest nightly price, before taxes")
	fl.Float64Var(&hotelRating, "min-rating", 0, "lowest guest rating out of 5")
	fl.IntSliceVar(&hotelClasses, "class", nil, "star classes to keep, 1-5 (repeat or comma-separate)")
	fl.BoolVar(&hotelFree, "free-cancellation", false, "only offers with free cancellation")
	fl.StringVar(&hotelCurrency, "currency", "USD", "currency of prices")
	fl.StringVar(&hotelSort, "sort", "", "relevance (default), price or rating")
	fl.IntVarP(&hotelNum, "num", "n", 0, "max results (default 20, up to 40)")

	rootCmd.AddCommand(placesCmd, shoppingCmd, flightsCmd, hotelsCmd)
}
