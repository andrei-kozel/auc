package httpapi

import "net/http"

// notImplementedM5 answers every M5 route with 501 not_implemented until its handler lands
// (docs/architecture/m5-design.md §11.2). One type implements PublicHandlers,
// PublicPageHandlers, DashboardHandlers, ReportHandlers, PrivacyHandlers and AdminHandlers:
// a method name means the same stub in each.
type notImplementedM5 struct{}

var (
	_ PublicHandlers     = notImplementedM5{}
	_ PublicPageHandlers = notImplementedM5{}
	_ DashboardHandlers  = notImplementedM5{}
	_ ReportHandlers     = notImplementedM5{}
	_ PrivacyHandlers    = notImplementedM5{}
	_ AdminHandlers      = notImplementedM5{}
)

func (notImplementedM5) Auctions(w http.ResponseWriter, r *http.Request)        { notImplemented(w, r) }
func (notImplementedM5) Auction(w http.ResponseWriter, r *http.Request)         { notImplemented(w, r) }
func (notImplementedM5) Participants(w http.ResponseWriter, r *http.Request)    { notImplemented(w, r) }
func (notImplementedM5) Lots(w http.ResponseWriter, r *http.Request)            { notImplemented(w, r) }
func (notImplementedM5) Ticket(w http.ResponseWriter, r *http.Request)          { notImplemented(w, r) }
func (notImplementedM5) GetSettings(w http.ResponseWriter, r *http.Request)     { notImplemented(w, r) }
func (notImplementedM5) PutSettings(w http.ResponseWriter, r *http.Request)     { notImplemented(w, r) }
func (notImplementedM5) PutVisibility(w http.ResponseWriter, r *http.Request)   { notImplemented(w, r) }
func (notImplementedM5) ListRedactions(w http.ResponseWriter, r *http.Request)  { notImplemented(w, r) }
func (notImplementedM5) CreateRedaction(w http.ResponseWriter, r *http.Request) { notImplemented(w, r) }
func (notImplementedM5) DeleteRedaction(w http.ResponseWriter, r *http.Request) { notImplemented(w, r) }
func (notImplementedM5) Summary(w http.ResponseWriter, r *http.Request)         { notImplemented(w, r) }
func (notImplementedM5) Viewers(w http.ResponseWriter, r *http.Request)         { notImplemented(w, r) }
func (notImplementedM5) Winners(w http.ResponseWriter, r *http.Request)         { notImplemented(w, r) }
func (notImplementedM5) SearchViewers(w http.ResponseWriter, r *http.Request)   { notImplemented(w, r) }
func (notImplementedM5) Viewer(w http.ResponseWriter, r *http.Request)          { notImplemented(w, r) }
func (notImplementedM5) Create(w http.ResponseWriter, r *http.Request)          { notImplemented(w, r) }
func (notImplementedM5) CreateRequest(w http.ResponseWriter, r *http.Request)   { notImplemented(w, r) }
func (notImplementedM5) RequestStatus(w http.ResponseWriter, r *http.Request)   { notImplemented(w, r) }
func (notImplementedM5) Login(w http.ResponseWriter, r *http.Request)           { notImplemented(w, r) }
func (notImplementedM5) Callback(w http.ResponseWriter, r *http.Request)        { notImplemented(w, r) }
func (notImplementedM5) Logout(w http.ResponseWriter, r *http.Request)          { notImplemented(w, r) }
func (notImplementedM5) Me(w http.ResponseWriter, r *http.Request)              { notImplemented(w, r) }
func (notImplementedM5) Users(w http.ResponseWriter, r *http.Request)           { notImplemented(w, r) }
func (notImplementedM5) User(w http.ResponseWriter, r *http.Request)            { notImplemented(w, r) }
func (notImplementedM5) GrantPlan(w http.ResponseWriter, r *http.Request)       { notImplemented(w, r) }
func (notImplementedM5) RevokeOverride(w http.ResponseWriter, r *http.Request)  { notImplemented(w, r) }
func (notImplementedM5) Block(w http.ResponseWriter, r *http.Request)           { notImplemented(w, r) }
func (notImplementedM5) Unblock(w http.ResponseWriter, r *http.Request)         { notImplemented(w, r) }
func (notImplementedM5) Reports(w http.ResponseWriter, r *http.Request)         { notImplemented(w, r) }
func (notImplementedM5) Report(w http.ResponseWriter, r *http.Request)          { notImplemented(w, r) }
func (notImplementedM5) ResolveReports(w http.ResponseWriter, r *http.Request)  { notImplemented(w, r) }
func (notImplementedM5) PrivacyRequests(w http.ResponseWriter, r *http.Request) { notImplemented(w, r) }
func (notImplementedM5) PrivacyRequest(w http.ResponseWriter, r *http.Request)  { notImplemented(w, r) }
func (notImplementedM5) ExecutePrivacy(w http.ResponseWriter, r *http.Request)  { notImplemented(w, r) }
func (notImplementedM5) RejectPrivacy(w http.ResponseWriter, r *http.Request)   { notImplemented(w, r) }
func (notImplementedM5) ExportPrivacy(w http.ResponseWriter, r *http.Request)   { notImplemented(w, r) }
func (notImplementedM5) Audit(w http.ResponseWriter, r *http.Request)           { notImplemented(w, r) }
func (notImplementedM5) Features(w http.ResponseWriter, r *http.Request)        { notImplemented(w, r) }
func (notImplementedM5) SetFeature(w http.ResponseWriter, r *http.Request)      { notImplemented(w, r) }
func (notImplementedM5) StartImport(w http.ResponseWriter, r *http.Request)     { notImplemented(w, r) }
func (notImplementedM5) StopImport(w http.ResponseWriter, r *http.Request)      { notImplemented(w, r) }
