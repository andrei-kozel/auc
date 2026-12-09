package dto

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

// jsonFields lists the JSON names of a struct's fields in order; an embedded struct is listed
// by its type name (as in TestDTOFieldAllowlists).
func jsonFields(typ reflect.Type) string {
	var got []string
	for f := range typ.Fields() {
		tag, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if tag == "" {
			tag = f.Name
		}
		got = append(got, tag)
	}
	return strings.Join(got, " ")
}

// M5 DTOs (docs/architecture/m5-design.md §3.6, §5.3, §6.1, §7.3, §8): every field is pinned,
// so a new one fails here until someone checks its audience.
func TestM5DTOFieldAllowlists(t *testing.T) {
	cases := map[string]struct {
		v    any
		want string
	}{
		// Public audience (V1).
		"PublicStreamer":        {PublicStreamer{}, "handle displayName private showNicknames showTotals"},
		"PublicWinner":          {PublicWinner{}, "lotNumber name nameHidden method chanceBp"},
		"PublicAuctionSummary":  {PublicAuctionSummary{}, "id name type typeLabel endedAt durationMs lotCount participantCount winner"},
		"PublicAuctionList":     {PublicAuctionList{}, "items nextCursor"},
		"PublicHistoryLot":      {PublicHistoryLot{}, "PublicLot nameHidden place won bidderCount"},
		"PublicAuctionDetail":   {PublicAuctionDetail{}, "PublicAuctionSummary lots totalsHidden nicknamesHidden"},
		"PublicParticipant":     {PublicParticipant{}, "nickname bids auctions wins"},
		"PublicParticipantList": {PublicParticipantList{}, "hidden items"},
		"PublicPopularLot":      {PublicPopularLot{}, "name type links auctions bidders wins"},
		"PublicPopularLots":     {PublicPopularLots{}, "type items"},
		"PublicLiveAuction":     {PublicLiveAuction{}, "id name type typeLabel createdAt"},
		"PublicLive":            {PublicLive{}, "state serverTimeMs seq auction timer lots moreLots totalsHidden chancesHidden"},
		"PublicClientConfig":    {PublicClientConfig{}, "turnstileSiteKey"},
		// The streamer's public-page settings (account audience).
		"PublicSettings":        {PublicSettings{}, "version private showNicknames showLiveTotals showHistoryTotals profanityFilter"},
		"AuctionVisibility":     {AuctionVisibility{}, "hidden"},
		"PublicRedaction":       {PublicRedaction{}, "id kind participantId nickname auctionId auctionName lotName byAdmin createdAt"},
		"PublicRedactionList":   {PublicRedactionList{}, "items"},
		"PublicRedactionCreate": {PublicRedactionCreate{}, "participantId"},
		"AuctionSummary":        {AuctionSummary{}, "id name type typeLabel status createdAt endedAt winner lotCount bidCount total hidden"},
		// Dashboard (privileged: the streamer, moderators with View amounts for the figures).
		"DashboardRange":    {DashboardRange{}, "from to tz type bucket"},
		"TypeCount":         {TypeCount{}, "type typeLabel count"},
		"DashboardBucket":   {DashboardBucket{}, "start count byType"},
		"DashboardAuctions": {DashboardAuctions{}, "total byType series"},
		"MoneyTotal":        {MoneyTotal{}, "currency amount"},
		"DashboardTotals":   {DashboardTotals{}, "points channelPoints donations manual money"},
		"DayCount":          {DayCount{}, "date bids"},
		"DashboardActivity": {DashboardActivity{}, "days weekdays"},
		"DashboardSummary":  {DashboardSummary{}, "range auctions totals activeViewers activity"},
		"ViewerStat":        {ViewerStat{}, "participantId nickname source amount bids auctions wins longestStreak currentStreak"},
		"DashboardViewers":  {DashboardViewers{}, "items"},
		"LotStat":           {LotStat{}, "key name type links auctions bidders amount wins"},
		"DashboardLots":     {DashboardLots{}, "items"},
		"WinnerRow":         {WinnerRow{}, "auctionId auctionName type typeLabel lotName method chanceBp total endedAt"},
		"DashboardWinners":  {DashboardWinners{}, "items nextCursor"},
		"ViewerMatch":       {ViewerMatch{}, "participantId nickname source"},
		"ViewerSearch":      {ViewerSearch{}, "items"},
		"ViewerBid":         {ViewerBid{}, "auctionId auctionName auctionHidden endedAt lotNumber lotName amount source createdAt message messageExpired"},
		"ViewerProfile":     {ViewerProfile{}, "participantId nickname source erased firstBidAt lastBidAt amount bids auctions wins items nextCursor"},
		// Reports and privacy requests (anyone; nothing about the sender comes back).
		"ReportCreate":          {ReportCreate{}, "handle targetKind auctionId lotNumber targetText category message locale turnstileToken"},
		"ReportCreated":         {ReportCreated{}, "id"},
		"PrivacyRequestCreate":  {PrivacyRequestCreate{}, "kind handles nicknames details verifyTwitch turnstileToken"},
		"PrivacyRequestCreated": {PrivacyRequestCreated{}, "id statusToken"},
		"PrivacyStatusRequest":  {PrivacyStatusRequest{}, "id token"},
		"PrivacyStatus":         {PrivacyStatus{}, "kind status createdAt closedAt"},
		// Admin (admin host only).
		"AdminMe":                 {AdminMe{}, "userId name sessionAgeS"},
		"AdminPlan":               {AdminPlan{}, "plan source until"},
		"AdminUserRow":            {AdminUserRow{}, "id handle displayName twitchId role createdAt blockedAt plan"},
		"AdminUserList":           {AdminUserList{}, "items"},
		"AdminLogin":              {AdminLogin{}, "provider providerUserId displayName linkedAt lastLoginAt"},
		"AdminSessionCounts":      {AdminSessionCounts{}, "app admin"},
		"AdminUserRef":            {AdminUserRef{}, "id handle displayName"},
		"AdminIntegration":        {AdminIntegration{}, "provider status"},
		"AdminReportCounts":       {AdminReportCounts{}, "open total"},
		"PlanOverride":            {PlanOverride{}, "id userId kind plan startsAt expiresAt reason createdBy createdAt revokedAt revokedBy"},
		"AdminUser":               {AdminUser{}, "AdminUserRow blockedReason logins sessions liveAuctionId endedAuctions moderatorOf moderators integrations overrides reports"},
		"PlanOverrideCreate":      {PlanOverrideCreate{}, "kind plan expiresAt reason"},
		"AdminReason":             {AdminReason{}, "reason"},
		"AdminReportGroup":        {AdminReportGroup{}, "key handle targetKind auctionId lotNumber targetText count categories firstAt lastAt reportIds"},
		"AdminReportGroups":       {AdminReportGroups{}, "groups nextCursor"},
		"AdminReport":             {AdminReport{}, "id handle targetKind auctionId lotNumber targetText category hasMessage message locale status resolution resolvedBy resolvedAt createdAt"},
		"ReportResolve":           {ReportResolve{}, "ids action participantId reason"},
		"AdminParticipant":        {AdminParticipant{}, "participantId handle source nickname erased identityMatch bids firstAt lastAt"},
		"AdminParticipants":       {AdminParticipants{}, "items"},
		"AdminPrivacyRequest":     {AdminPrivacyRequest{}, "id kind status handles nicknames details twitchUserId requesterUserId scope decidedBy decisionReason createdAt closedAt redactedAt candidates"},
		"AdminPrivacyRequests":    {AdminPrivacyRequests{}, "items nextCursor"},
		"PrivacyExecute":          {PrivacyExecute{}, "participantIds reason"},
		"AuditRow":                {AuditRow{}, "id adminId action targetKind targetId reason summary at"},
		"AuditList":               {AuditList{}, "items nextCursor"},
		"AccessExport":            {AccessExport{}, "generatedAt participants"},
		"AccessExportParticipant": {AccessExportParticipant{}, "handle source nickname bids"},
		"AccessExportBid":         {AccessExportBid{}, "auctionId auctionName endedAt lotName amount createdAt message"},
	}
	for name, c := range cases {
		if got := jsonFields(reflect.TypeOf(c.v)); got != c.want {
			t.Errorf("%s fields = %q, want %q", name, got, c.want)
		}
	}
}

// V1 (m5-design §1.1, §12.2): no public response type, nor anything it embeds or nests, has
// a field that can hold a per-person amount, a message, a bid, participant, external or user
// id, or a currency. The full reflection test over dto/public.go with responses from a fixture
// lands with the handlers (M5 PR 7); this one holds the shapes from day one.
func TestPublicDTOsHaveNoPrivateFields(t *testing.T) {
	banned := map[string]bool{
		"amount": true, "originalAmount": true, "message": true, "bidId": true, "participantId": true,
		"externalId": true, "currency": true, "userId": true, "inboxId": true, "redemptionId": true,
	}
	seen := map[reflect.Type]bool{}
	var walk func(path string, typ reflect.Type)
	walk = func(path string, typ reflect.Type) {
		for typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice || typ.Kind() == reflect.Array || typ.Kind() == reflect.Map {
			typ = typ.Elem()
		}
		if typ.Kind() != reflect.Struct || typ == reflect.TypeFor[time.Time]() || seen[typ] {
			return
		}
		seen[typ] = true
		for f := range typ.Fields() {
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if name == "" {
				name = f.Name
			}
			if banned[name] {
				t.Errorf("%s.%s: public DTOs must not carry %q", path, f.Name, name)
			}
			walk(path+"."+f.Name, f.Type)
		}
	}
	for _, v := range []any{
		PublicStreamer{}, PublicAuctionList{}, PublicAuctionDetail{}, PublicParticipantList{},
		PublicPopularLots{}, PublicLive{}, PublicClientConfig{},
	} {
		walk(reflect.TypeOf(v).Name(), reflect.TypeOf(v))
	}
}

// The defaults match migration 00013's column defaults (ADR-0013 §6, PD5-2, PD5-13).
func TestDefaultPublicSettings(t *testing.T) {
	want := PublicSettings{Version: 0, Private: false, ShowNicknames: false, ShowLiveTotals: true, ShowHistoryTotals: false, ProfanityFilter: true}
	if got := DefaultPublicSettings(); got != want {
		t.Errorf("defaults = %+v, want %+v", got, want)
	}
}

// JSON shapes the frontend relies on: nulls in the access export, omitted optional fields.
func TestM5JSONShapes(t *testing.T) {
	out := marshal(t, AccessExportBid{AuctionID: "a", CreatedAt: time.Unix(0, 0).UTC()})
	if !strings.Contains(out, `"endedAt":null`) || !strings.Contains(out, `"message":null`) {
		t.Errorf("access export bid: %s", out)
	}
	out = marshal(t, PublicLive{State: PublicLiveNone, ServerTimeMs: 5, Lots: []PublicLot{}})
	if out != `{"state":"none","serverTimeMs":5,"lots":[],"moreLots":0,"totalsHidden":false,"chancesHidden":false}` {
		t.Errorf("public live none: %s", out)
	}
	out = marshal(t, PublicHistoryLot{PublicLot: PublicLot{Number: 1, Name: "x", Links: []Link{}}, Place: 1})
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(out), &obj); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"number", "name", "links", "place", "won", "bidderCount"} {
		if _, ok := obj[k]; !ok {
			t.Errorf("history lot misses %q: %s", k, out)
		}
	}
	for _, k := range []string{"total", "contributors", "chanceBp", "nameHidden", "PublicLot"} {
		if _, ok := obj[k]; ok {
			t.Errorf("history lot has %q without totals or nicknames: %s", k, out)
		}
	}
	if out := marshal(t, AuctionSummary{ID: "a"}); strings.Contains(out, "hidden") {
		t.Errorf("visible auction summary carries hidden: %s", out)
	}
}
