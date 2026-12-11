package main

import (
	"sync"
	"sync/atomic"
    "net/http"
		"github.com/azukaar/cosmos-server/src/dnsrecords"
	"github.com/azukaar/cosmos-server/src/utils"
		"github.com/azukaar/cosmos-server/src/user"
		"github.com/azukaar/cosmos-server/src/configapi"
		"github.com/azukaar/cosmos-server/src/proxy"
		"github.com/azukaar/cosmos-server/src/docker"
		"github.com/azukaar/cosmos-server/src/authorizationserver"
		"github.com/azukaar/cosmos-server/src/market"
		"github.com/azukaar/cosmos-server/src/constellation"
		"github.com/azukaar/cosmos-server/src/metrics"
		"github.com/azukaar/cosmos-server/src/cron"
		"github.com/azukaar/cosmos-server/src/storage"
		"github.com/azukaar/cosmos-server/src/backups"
		"github.com/azukaar/cosmos-server/src/pro"
		"github.com/gorilla/mux"
		"time"
		"os"
		"net"
		"strings"
		"path"
		"github.com/go-chi/httprate"
		"crypto/tls"
		"crypto/x509"
		"github.com/foomo/tlsconfig"
		"context"
    "net/http/pprof"
)

var serverPortHTTP = ""
var serverPortHTTPS = ""
var HTTPServer *http.Server
var HTTPServer2 *http.Server

func startHTTPServer(router *mux.Router) error {
	utils.HTTPSListening = false
	utils.IsHTTPS = false

	HTTPServer2 = nil
	HTTPServer = &http.Server{
		Addr: "0.0.0.0:" + serverPortHTTP,
		ReadTimeout: 0,
		ReadHeaderTimeout: 10 * time.Second,
		WriteTimeout: 0,
		IdleTimeout: 30 * time.Second,
		Handler: router,
		DisableGeneralOptionsHandler: true,
	}
	
	if utils.IsInsideContainer && !utils.IsHostNetwork {
		docker.CheckPorts()
	} else {
		proxy.InitInternalSocketProxy()
	}
	
	// Publish mDNS 
	if utils.GetMainConfig().HTTPConfig.PublishMDNS {
		proxy.PublishAllMDNSFromConfig()
	}

	utils.Log("Listening to HTTP on : 0.0.0.0:" + serverPortHTTP)

	return HTTPServer.ListenAndServe()
}

var primaryCert *tls.Certificate
var secondaryCert *tls.Certificate

// GetCertificate returns the certificate of the hostname of the handshake.
// Its zone decides, no server-wide mode comes first: the certificate provided
// for the zone, the one the cluster issued for it, or the self-signed one.
// Whenever the right certificate is not there (yet), the next best one serves:
// the node's own, itself the self-signed one until Let's Encrypt answers.
func GetCertificate(clientHello *tls.ClientHelloInfo) (*tls.Certificate, error) {
	config := utils.GetMainConfig()

	host := clientHello.ServerName
	if host == "" {
		// If SNI is not used, check the connection's IP
		if clientHello.Conn != nil {
			host = clientHello.Conn.RemoteAddr().String()
			// Extract just the IP from the address
			if h, _, err := net.SplitHostPort(host); err == nil {
				host = h
			}
		}
	}

	mode, zone := utils.HostHTTPSMode(config, host)
	switch mode {
	case utils.HTTPSCertModeList["SELFSIGNED"], utils.HTTPSCertModeList["DISABLED"]:
		return secondaryCert, nil
	case utils.HTTPSCertModeList["PROVIDED"]:
		if zone == -1 {
			// a server-wide provided certificate not moved into zones yet
			return primaryCert, nil
		}
		if cert := providedCertFor(config.HTTPConfig.DNSZones[zone].Zone); cert != nil {
			return cert, nil
		}
		return secondaryCert, nil
	}

	// what Let's Encrypt cannot certify: an IP, localhost, a .local name
	if net.ParseIP(host) != nil || strings.HasSuffix(host, ".local") || host == "localhost" {
		utils.Debug("Using self-signed certificate for: " + host)
		return secondaryCert, nil
	}

	if cert := zoneCertFor(host); cert != nil {
		return cert, nil
	}
	if cert := localCertFor(host); cert != nil {
		return cert, nil
	}

	// Nothing issued for the host: the node's own certificate — unless only
	// the self-signed one names it, as for a hostname Let's Encrypt could not
	// certify (an sslip.io name over a private address, a failed order).
	if !certNames(primaryCert, host) && certNames(secondaryCert, host) {
		return secondaryCert, nil
	}
	return primaryCert, nil
}

// loadCertPair parses one of the two node-wide certificate pairs. A pair that
// is not configured at all is not an error: only the pair selected by
// HTTPSCertificateMode has to be usable, and GetCertificate serves whichever
// pair is loaded, so an empty one must not stop the server. A pair that is
// configured and cannot be parsed IS an error - that is the certificate the
// listener is about to serve.
func loadCertPair(cert string, key string) (*tls.Certificate, error) {
	if cert == "" && key == "" {
		return &tls.Certificate{}, nil
	}
	pair, err := tls.X509KeyPair(([]byte)(cert), ([]byte)(key))
	if err != nil {
		return nil, err
	}
	return &pair, nil
}

// certNames reports whether a loaded certificate names the host.
func certNames(cert *tls.Certificate, host string) bool {
	if cert == nil || len(cert.Certificate) == 0 {
		return false
	}
	leaf := cert.Leaf
	if leaf == nil {
		parsed, err := x509.ParseCertificate(cert.Certificate[0])
		if err != nil {
			return false
		}
		leaf = parsed
	}
	return leaf.VerifyHostname(host) == nil
}

type loadedZoneCert struct {
	cert  *tls.Certificate
	hosts []string
}

// zone name -> certificate, swapped whole so handshakes never lock
var zoneCertStore atomic.Value

// zone name -> the certificate provided for it, same swap
var providedCertStore atomic.Value

// domain -> the certificate this server got for it by itself, same swap
var localCertStore atomic.Value

// loadZoneCertStore rebuilds the serving store from the config. No restart
// needed: a certificate received from the cluster is served right away.
func loadZoneCertStore() {
	store := map[string]loadedZoneCert{}
	for zone, zoneCert := range utils.GetMainConfig().HTTPConfig.ZoneCerts {
		cert, err := tls.X509KeyPair([]byte(zoneCert.TLSCert), []byte(zoneCert.TLSKey))
		if err != nil {
			utils.Error("Zones: cannot load the certificate of "+zone, err)
			continue
		}
		store[zone] = loadedZoneCert{cert: &cert, hosts: zoneCert.Hosts}
	}
	zoneCertStore.Store(store)

	local := map[string]loadedZoneCert{}
	for zone, localCert := range utils.GetMainConfig().HTTPConfig.LocalCerts {
		cert, err := tls.X509KeyPair([]byte(localCert.TLSCert), []byte(localCert.TLSKey))
		if err != nil {
			utils.Error("Cannot load the certificate of "+zone, err)
			continue
		}
		local[zone] = loadedZoneCert{cert: &cert, hosts: localCert.Hosts}
	}
	localCertStore.Store(local)

	provided := map[string]*tls.Certificate{}
	for _, zone := range utils.GetMainConfig().HTTPConfig.DNSZones {
		if zone.HTTPSCertificateMode != utils.HTTPSCertModeList["PROVIDED"] {
			continue
		}
		cert, err := tls.X509KeyPair([]byte(zone.TLSCert), []byte(zone.TLSKey))
		if err != nil {
			utils.Error("Zones: cannot load the certificate provided for "+zone.Zone+", serving the self-signed one", err)
			continue
		}
		provided[zone.Zone] = &cert
	}
	providedCertStore.Store(provided)
}

// providedCertFor returns the certificate provided for a zone, nil when it
// cannot be used
func providedCertFor(zone string) *tls.Certificate {
	store, _ := providedCertStore.Load().(map[string]*tls.Certificate)
	return store[zone]
}

// zoneCertFor returns the certificate of the zone owning the host, nil when
// the zone has none (yet) or it does not cover the host: the node's own
// certificate keeps serving until the zone's one does.
func zoneCertFor(host string) *tls.Certificate {
	zones := utils.GetMainConfig().HTTPConfig.DNSZones
	i := utils.FindZone(zones, host)
	if i == -1 {
		return nil
	}
	store, _ := zoneCertStore.Load().(map[string]loadedZoneCert)

	loaded, ok := store[zones[i].Zone]
	if !ok || !utils.CertCovers(loaded.hosts, strings.ToLower(host)) {
		return nil
	}
	return loaded.cert
}

// localCertFor returns the certificate this server got by itself for the
// domain of the host, nil when there is none (yet) or it does not cover it
func localCertFor(host string) *tls.Certificate {
	store, _ := localCertStore.Load().(map[string]loadedZoneCert)
	loaded, ok := store[utils.LocalCertZone(utils.GetMainConfig(), host)]
	if !ok || !utils.CertCovers(loaded.hosts, strings.ToLower(host)) {
		return nil
	}
	return loaded.cert
}

// issueLocalCerts orders the certificates this server gets by itself over
// HTTP-01, one per domain: a hostname that fails validation only costs its
// own domain. There is no backoff on purpose: every restart and save asks
// again, as that is how the user fixes what made it fail.
func issueLocalCerts(hosts []string, force bool) {
	config := utils.GetMainConfig()
	groups := utils.LocalCertGroups(config, hosts)
	toIssue := utils.LocalCertsToIssue(config, hosts, force)

	baseMainConfig := utils.GetBaseMainConfig()
	changed := false
	for zone := range baseMainConfig.HTTPConfig.LocalCerts {
		if _, ok := groups[zone]; !ok {
			// its hostnames are gone (or moved under a domain with a certificate of its own)
			delete(baseMainConfig.HTTPConfig.LocalCerts, zone)
			changed = true
		}
	}
	if changed {
		utils.SetBaseMainConfig(baseMainConfig)
	}

	for zone, wanted := range toIssue {
		utils.Log("Getting a Let's Encrypt certificate for " + zone + ": " + strings.Join(wanted, ", "))
		pub, priv := utils.DoLetsEncrypt(wanted, nil)
		if pub == "" || priv == "" {
			utils.MajorError("Couldn't get the TLS certificate of "+zone+". Keeping the previous one if any, the self-signed one otherwise", nil)
			continue
		}

		baseMainConfig = utils.GetBaseMainConfig()
		if baseMainConfig.HTTPConfig.LocalCerts == nil {
			baseMainConfig.HTTPConfig.LocalCerts = map[string]utils.ZoneCert{}
		}
		baseMainConfig.HTTPConfig.LocalCerts[zone] = utils.ZoneCert{
			TLSCert:    pub,
			TLSKey:     priv,
			Hosts:      wanted,
			ValidUntil: time.Now().AddDate(0, 0, 90),
		}
		utils.SetBaseMainConfig(baseMainConfig)
		utils.Log("Saved the Let's Encrypt certificate of " + zone)

		utils.TriggerEvent(
			"cosmos.proxy.certificate",
			"Cosmos Certificate Renewed",
			"important",
			"",
			map[string]interface{}{
				"zone":    zone,
				"domains": wanted,
			})

		utils.WriteNotification(utils.Notification{
			Recipient: "admin",
			Title:     "header.notification.title.certificateRenewed",
			Message:   "header.notification.message.certificateRenewed",
			Vars:      strings.Join(wanted, ", "),
			Level:     "info",
		})
	}

	// the single certificate of older versions is done once every domain has
	// its own: the self-signed one then backs the hostnames no certificate covers
	baseMainConfig = utils.GetBaseMainConfig()
	legacy := baseMainConfig.HTTPConfig
	if len(legacy.TLSKeyHostsCached) > 0 && len(utils.LocalCertsToIssue(baseMainConfig, hosts, false)) == 0 && localCertsCoverAll(baseMainConfig, groups) {
		baseMainConfig.HTTPConfig.TLSCert = legacy.SelfTLSCert
		baseMainConfig.HTTPConfig.TLSKey = legacy.SelfTLSKey
		baseMainConfig.HTTPConfig.TLSKeyHostsCached = []string{}
		baseMainConfig.HTTPConfig.TLSValidUntil = legacy.SelfTLSValidUntil
		utils.SetBaseMainConfig(baseMainConfig)
		utils.Log("Every domain has its own certificate now, the shared one is retired")
	}
}

// localCertsCoverAll reports whether every group has a certificate of its own
func localCertsCoverAll(config utils.Config, groups map[string][]string) bool {
	for zone, wanted := range groups {
		cert, ok := config.HTTPConfig.LocalCerts[zone]
		if !ok || !utils.CertCovers(cert.Hosts, wanted[0]) {
			return false
		}
	}
	return true
}

// how long a server that joined a cluster waits for its zones before getting
// its certificates on its own
const zonesPendingTimeout = 10 * time.Minute

var zonesPendingSince time.Time
var zonesPendingWatch sync.Once

// waitForZones reports whether the local certificate has to wait for the zones
// of the cluster. The first time it does, it arranges for the server to come
// back once they are there (or once waiting is pointless).
func waitForZones() bool {
	if !utils.ZonesPending() {
		return false
	}
	if zonesPendingSince.IsZero() {
		zonesPendingSince = time.Now()
	}
	if time.Since(zonesPendingSince) > zonesPendingTimeout {
		return false
	}

	zonesPendingWatch.Do(func() {
		go func() {
			for utils.ZonesPending() && time.Since(zonesPendingSince) <= zonesPendingTimeout {
				time.Sleep(5 * time.Second)
			}
			utils.Log("Zones: cluster state received, getting the certificates")
			RestartHTTPServer()
		}()
	})
	return true
}

// failed issuances are not retried before this long, whatever asks for them
const zoneIssueRetryDelay = time.Hour

var zoneIssueLock sync.Mutex
var lastZoneIssueFailure = map[string]time.Time{}

// issueZoneCerts obtains the certificates of the explicit zones that need one.
// Only the zone issuer does it, everyone else receives them from the cluster.
func issueZoneCerts(force bool) {
	zoneIssueLock.Lock()
	defer zoneIssueLock.Unlock()

	// read under the lock: a caller that waited for an issuance to finish must
	// see the certificate it produced, not order it a second time
	config := utils.GetMainConfig()
	if !utils.IsZoneIssuer() {
		return
	}
	// the zones decide, not the issuer's own setup: an HTTP-only leader still
	// issues for the servers of its cluster. Alone, it has no use for them.
	if utils.ServerHTTPSDisabled(config.HTTPConfig) && !config.ConstellationConfig.Enabled {
		return
	}

	issued := false

	for name, wanted := range utils.ZoneCertsToIssue(config, force) {
		i := utils.FindZone(config.HTTPConfig.DNSZones, name)
		if i == -1 {
			continue
		}
		zone := config.HTTPConfig.DNSZones[i]

		if !force && time.Since(lastZoneIssueFailure[name]) < zoneIssueRetryDelay {
			continue
		}

		utils.Log("Zones: getting a certificate for " + name + ": " + strings.Join(wanted, ", "))
		pub, priv := utils.DoLetsEncrypt(wanted, &zone)
		if pub == "" || priv == "" {
			lastZoneIssueFailure[name] = time.Now()
			utils.MajorError("Zones: couldn't get the TLS certificate of "+name+". Keeping the previous certificate if any", nil)
			continue
		}
		delete(lastZoneIssueFailure, name)
		issued = true

		zoneCert := utils.ZoneCert{
			TLSCert:    pub,
			TLSKey:     priv,
			Hosts:      wanted,
			ValidUntil: time.Now().AddDate(0, 0, 90),
			IssuedBy:   config.ConstellationConfig.ThisDeviceName,
		}

		baseMainConfig := utils.GetBaseMainConfig()
		if baseMainConfig.HTTPConfig.ZoneCerts == nil {
			baseMainConfig.HTTPConfig.ZoneCerts = map[string]utils.ZoneCert{}
		}
		baseMainConfig.HTTPConfig.ZoneCerts[name] = zoneCert
		utils.SetBaseMainConfig(baseMainConfig)

		utils.TriggerEvent(
			"cosmos.proxy.certificate",
			"Cosmos Certificate Renewed",
			"important",
			"",
			map[string]interface{}{
				"zone":    name,
				"domains": wanted,
		})

		utils.WriteNotification(utils.Notification{
			Recipient: "admin",
			Title: "header.notification.title.certificateRenewed",
			Message: "header.notification.message.certificateRenewed",
			Vars: strings.Join(wanted, ", "),
			Level: "info",
		})
	}

	if issued {
		utils.PublishZoneCerts()
	}
}

// refreshZoneCerts is the no-restart path: the issuer found out while running
// (leadership gained, new hostname in the cluster) that a zone needs a certificate.
func refreshZoneCerts() {
	issueZoneCerts(false)
	loadZoneCertStore()
}

// plainHTTPHandler answers on the HTTP port of a server that serves HTTPS: the
// hostnames of an HTTP-only zone are served there, everything else lives on HTTPS
func plainHTTPHandler(router http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if utils.HostIsHTTPOnly(utils.GetMainConfig(), r.Host) {
			router.ServeHTTP(w, r)
			return
		}
		http.NotFound(w, r)
	})
}

func startHTTPSServer(router *mux.Router) error {
	//config  := utils.GetMainConfig()

	// IsHTTPS is about the server's own hostname: on a server that serves both,
	// it follows the zone of that hostname
	utils.HTTPSListening = true
	utils.IsHTTPS = !utils.HostIsHTTPOnly(utils.GetMainConfig(), utils.GetMainConfig().HTTPConfig.Hostname)

	go (func () {
		httpRouter := plainHTTPHandler(router)

		HTTPServer2 = &http.Server{
			Addr: "0.0.0.0:" + serverPortHTTP,
			ReadTimeout: 0,
			ReadHeaderTimeout: 10 * time.Second,
			WriteTimeout: 0,
			IdleTimeout: 30 * time.Second,
			Handler: httpRouter,
			DisableGeneralOptionsHandler: true,
		}

		err := HTTPServer2.ListenAndServe()
		
		if err != nil && err != http.ErrServerClosed {
			utils.Fatal("Listening to HTTP (Redirecting to HTTPS)", err)
		}
	})()

	utils.Log("Listening to HTTP on :" + serverPortHTTP)
	utils.Log("Listening to HTTPS on :" + serverPortHTTPS)

	config := utils.GetMainConfig()
	HTTPConfig := config.HTTPConfig

	var tlsCert = HTTPConfig.TLSCert
	var tlsKey= HTTPConfig.TLSKey
	
	if (HTTPConfig.HTTPSCertificateMode == utils.HTTPSCertModeList["SELFSIGNED"]) {
		tlsCert = HTTPConfig.SelfTLSCert
		tlsKey = HTTPConfig.SelfTLSKey
	}
	
	tlsConf := tlsconfig.NewServerTLSConfig(tlsconfig.TLSModeServerStrict)

	cert, errCert := tls.X509KeyPair(([]byte)(tlsCert), ([]byte)(tlsKey))
	if errCert != nil {
		config.HTTPConfig.ForceHTTPSCertificateRenewal = true
		utils.SetBaseMainConfig(config)
		utils.Fatal("Getting Certificate pair", errCert)
	}

	tlsConf.Certificates = []tls.Certificate{cert}

	// The two node-wide pairs are not both configured: HTTPSCertificateMode picks
	// which one the listener serves, and on a fresh install the other one is
	// still empty (the self-signed pair is generated by the renewal loop, the
	// Let's Encrypt pair after the first order). Parsing the pair that is not
	// used must not take the whole server down with a Fatal.
	primaryCert, errCert = loadCertPair(HTTPConfig.TLSCert, HTTPConfig.TLSKey)
	if errCert != nil {
		config.HTTPConfig.ForceHTTPSCertificateRenewal = true
		utils.SetBaseMainConfig(config)
		utils.Fatal("Getting Certificate pair", errCert)
	}

	secondaryCert, errCert = loadCertPair(HTTPConfig.SelfTLSCert, HTTPConfig.SelfTLSKey)
	if errCert != nil {
		config.HTTPConfig.ForceHTTPSCertificateRenewal = true
		utils.SetBaseMainConfig(config)
		utils.Fatal("Getting Certificate pair", errCert)
	}

	HTTPServer = &http.Server{
    TLSConfig: &tls.Config{
			GetCertificate: GetCertificate,
		},
		Addr: "0.0.0.0:" + serverPortHTTPS,
		ReadTimeout: 0,
		ReadHeaderTimeout: 10 * time.Second,
		WriteTimeout: 0,
		IdleTimeout: 30 * time.Second,
		Handler: router,
		DisableGeneralOptionsHandler: true,
	}

	// Redirect ports 
	if utils.IsInsideContainer && !utils.IsHostNetwork {
		docker.CheckPorts()
	} else {
		proxy.InitInternalSocketProxy()
	}

	// Publish mDNS 
	if config.HTTPConfig.PublishMDNS {
		proxy.PublishAllMDNSFromConfig()
	}

	utils.Log("Now listening to HTTPS on :" + serverPortHTTPS)

	return HTTPServer.ListenAndServeTLS("", "")
}

func tokenMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Del("x-cosmos-user")
		r.Header.Del("x-cosmos-role")
		r.Header.Del("x-cosmos-user-role")
		r.Header.Del("x-cosmos-mfa")

		// Logout should always work regardless of token state
		if r.URL.Path == "/cosmos/api/logout" {
			next.ServeHTTP(w, r)
			return
		}

		// API Token path (checked first)
		// Support token via Authorization header or query param (for WebSocket)
		authHeader := r.Header.Get("Authorization")
		if !strings.HasPrefix(authHeader, "Bearer cosmos_") {
			if qToken := r.URL.Query().Get("token"); strings.HasPrefix(qToken, "cosmos_") {
				authHeader = "Bearer " + qToken
			}
		}
		if strings.HasPrefix(authHeader, "Bearer cosmos_") {
			rawToken := strings.TrimPrefix(authHeader, "Bearer ")

			// Shared with the registry protocol auth path (src/pro/registry_auth.go).
			var matchedToken *utils.APITokenConfig
			matchedName, foundToken, tokenOK := utils.VerifyAPIToken(rawToken)
			if tokenOK {
				matchedToken = &foundToken
			}

			if matchedToken == nil {
				utils.Error("API Token: Invalid token presented", nil)
				utils.HTTPError(w, "Invalid API token", http.StatusUnauthorized, "AT001")
				return
			}

			if !matchedToken.ExpiresAt.IsZero() && time.Now().After(matchedToken.ExpiresAt) {
				utils.Error("API Token: Token expired: "+matchedName, nil)
				utils.TriggerEvent(
					"cosmos.api.token.expired",
					"API Token expired",
					"warning",
					"token@"+matchedName,
					map[string]interface{}{
						"tokenName": matchedName,
						"expiresAt": matchedToken.ExpiresAt,
					},
				)
				utils.HTTPError(w, "API token has expired", http.StatusUnauthorized, "AT004")
				return
			}

			clientIP, _ := r.Context().Value("ClientID").(string)
			remoteAddr, _, _ := net.SplitHostPort(r.RemoteAddr)

			if !utils.CheckIPAccess(clientIP, remoteAddr, matchedToken.RestrictToConstellation, matchedToken.IPWhitelist) {
				utils.Error("API Token: IP not allowed for token " + matchedName, nil)
				utils.TriggerEvent(
					"cosmos.api.token.ip_blocked",
					"API Token IP blocked",
					"warning",
					"token@"+matchedName,
					map[string]interface{}{
						"clientID":  clientIP,
						"tokenName": matchedName,
					},
				)
				utils.HTTPError(w, "Access denied", http.StatusForbidden, "AT002")
				return
			}

			utils.TriggerEvent(
				"cosmos.api.token.used",
				"API Token used",
				"info",
				"token@"+matchedName,
				map[string]interface{}{
					"clientID":  clientIP,
					"tokenName": matchedName,
					"owner":     matchedToken.Owner,
					"path":      r.URL.Path,
					"method":    r.Method,
				},
			)

			ctx := context.WithValue(r.Context(), utils.AuthCtxKey, &utils.AuthContext{
				Nickname: matchedToken.Owner,
				Role:     0,
				UserRole: 0,
				MFAState: 0,
				APIToken: &utils.APITokenContext{
					Name:        matchedName,
					Owner:       matchedToken.Owner,
					Permissions: matchedToken.Permissions,
				},
			})
			r = r.WithContext(ctx)

			next.ServeHTTP(w, r)
			return
		}

		// JWT Cookie path (existing logic)
		permissions, isSudoed, u, err := user.RefreshUserToken(w, r)

		if err != nil {
			return
		}

		// Compute Role for backward compat (proxy headers, OAuth2, etc.)
		effectiveRole := u.Role
		if utils.RoleHasSudoPermissions(u.Role) && !isSudoed {
			effectiveRole = utils.USER
		}

		ctx := context.WithValue(r.Context(), utils.AuthCtxKey, &utils.AuthContext{
			Nickname:    u.Nickname,
			Role:        effectiveRole,
			UserRole:    u.Role,
			Permissions: permissions,
			IsSudoed:    isSudoed,
			MFAState:    int(u.MFAState),
		})
		r = r.WithContext(ctx)

		next.ServeHTTP(w, r)
	})
}

func SecureAPI(userRouter *mux.Router, public bool, publicCors bool, strict bool) {
	if(!public) {
		userRouter.Use(tokenMiddleware)
	}

	if(strict) {
		// Login, sudo, MFA, password reset, register and setup. Every field is
		// explicit on purpose: this policy must never inherit the deployment
		// profile, whose Pro values are sized for serving traffic, not for the
		// one router an attacker brute-forces. A failed login is a POST (x5)
		// answered 401 (x30) = 150 budget, so 3000 is 20 failed attempts per
		// hour per source IP before a 1h strike, three strikes is a 4h ban.
		userRouter.Use(proxy.SmartShieldMiddleware(
			"__COSMOS-strict",
			utils.ProxyRouteConfig{
				Name: "Cosmos-Internal-login",
				SmartShield: utils.SmartShieldPolicy{
					Enabled:               true,
					PolicyStrictness:      utils.STRICT,
					PerUserTimeBudget:     0,
					PerUserRequestLimit:   3000,
					PerUserByteLimit:      1024 * 1024 * 1024, // 1GB
					PerUserSimultaneous:   20,
					MaxGlobalSimultaneous: 2000,
					PrivilegedGroups:      utils.ADMIN,
				},
			},
		))
	} else {
		userRouter.Use(proxy.SmartShieldMiddleware(
			"__COSMOS",
			utils.ProxyRouteConfig{
				Name: "Cosmos-Internal",
				SmartShield: utils.SmartShieldPolicy{
					Enabled: true,
					PolicyStrictness: 2,
				},
			},
		))
	}

	if(publicCors || public) {
		userRouter.Use(utils.PublicCORS)
	}

	userRouter.Use(utils.MiddlewareTimeout(45 * time.Second))
	userRouter.Use(httprate.Limit(500, 1*time.Minute, 
		httprate.WithKeyFuncs(httprate.KeyByIP),
    	httprate.WithLimitHandler(func(w http.ResponseWriter, r *http.Request) {
			utils.Error("Too many requests. Throttling", nil)
			utils.HTTPError(w, "Too many requests", 
				http.StatusTooManyRequests, "HTTP003")
			return 
		}),
	))
}

func CertificateIsExpiredSoon(validUntil time.Time) bool {
	// allow 5 days of leeway
	isValid := time.Now().Add(45 * 24 * time.Hour).Before(validUntil)
	if !isValid {
		utils.TriggerEvent(
			"cosmos.proxy.certificate",
			"Cosmos Certificate Expire Soon",
			"warning",
			"",
			map[string]interface{}{
		})

		utils.Log("Certificate is not valid anymore. Needs refresh")
	}
	return isValid
}

func CertificateIsExpired(validUntil time.Time) bool {
	// allow 5 days of leeway
	isValid := time.Now().Before(validUntil)
	if !isValid {
		utils.Log("Certificate is not valid anymore. Needs refresh")
	}
	return isValid
}

func InitServer() *mux.Router {
	utils.RestartHTTPServer = RestartHTTPServer
	utils.RefreshZoneCerts = refreshZoneCerts
	utils.ReloadZoneCerts = loadZoneCertStore
	baseMainConfig := utils.GetBaseMainConfig()

	// a legacy HTTPS setup (upgrade, or a client still writing the old fields) moves into zones
	zonesBefore := len(baseMainConfig.HTTPConfig.DNSZones)
	if utils.MigrateToZones(&baseMainConfig, false) {
		utils.Log("Zones: moved the HTTPS setup of this server into zones")
		utils.SetBaseMainConfig(baseMainConfig)
		// nothing to hand over when the zones of the cluster already covered it
		if len(baseMainConfig.HTTPConfig.DNSZones) > zonesBefore {
			utils.PublishMigratedZones(baseMainConfig.HTTPConfig.DNSZones)
		}
	}
	config := utils.GetMainConfig()
	HTTPConfig := config.HTTPConfig
	serverPortHTTP = HTTPConfig.HTTPPort
	serverPortHTTPS = HTTPConfig.HTTPSPort

	var tlsCert = HTTPConfig.TLSCert
	var tlsKey = HTTPConfig.TLSKey
	var selfTLSCert = HTTPConfig.SelfTLSCert
	var selfTLSKey = HTTPConfig.SelfTLSKey

	if ((HTTPConfig.AuthPublicKey == "" || HTTPConfig.AuthPrivateKey == "") && HTTPConfig.GenerateMissingAuthCert) {
		utils.Log("Generating new Auth ED25519 certificate")
		pub, priv := utils.GenerateEd25519Certificates()
		
		baseMainConfig.HTTPConfig.AuthPublicKey = pub
		baseMainConfig.HTTPConfig.AuthPrivateKey = priv
		utils.SetBaseMainConfig(baseMainConfig)

		utils.Log("Saved new Auth ED25519 certificate")
	}

	domains := utils.GetAllHostnames(true)
	oldDomains := baseMainConfig.HTTPConfig.TLSKeyHostsCached
	// falledBack := false

	// Check if self-signed certificate needs refresh
	selfSignedNeedsRefresh := baseMainConfig.HTTPConfig.ForceHTTPSCertificateRenewal ||
			(selfTLSCert == "" || selfTLSKey == "") ||
			utils.HasAnyNewItem(domains, baseMainConfig.HTTPConfig.SelfTLSKeyHostsCached) ||
			!CertificateIsExpiredSoon(baseMainConfig.HTTPConfig.SelfTLSValidUntil)
	
	// Always ensure we have a valid self-signed certificate
	if selfSignedNeedsRefresh {
			utils.Log("Generating new self-signed TLS certificate for domains: " + strings.Join(domains, ", "))
			pub, priv, err := utils.GenerateRSAWebCertificates(domains)
			baseMainConfig = utils.GetBaseMainConfig()

			if err != nil {
					utils.Error("Generating self-signed TLS certificate", err)
			} else {
					baseMainConfig.HTTPConfig.SelfTLSCert = pub
					baseMainConfig.HTTPConfig.SelfTLSKey = priv
					baseMainConfig.HTTPConfig.SelfTLSKeyHostsCached = domains
					baseMainConfig.HTTPConfig.SelfTLSValidUntil = time.Now().AddDate(0, 0, 364)
					utils.SetBaseMainConfig(baseMainConfig)
					utils.Log("Saved new self-signed TLS certificate")
					
					selfTLSCert = pub
					selfTLSKey = priv
			}
	}

	// zones with a DNS provider have a certificate of their own, the node's one covers the rest
	localDomains := domains
	if config.HTTPConfig.HTTPSCertificateMode == utils.HTTPSCertModeList["LETSENCRYPT"] {
		localDomains = utils.LetsEncryptValidOnly(utils.LocalCertHostnames(config, domains), false)
	}
	forceRenewal := baseMainConfig.HTTPConfig.ForceHTTPSCertificateRenewal

	// Check if Let's Encrypt certificate needs refresh
	letsEncryptNeedsRefresh := baseMainConfig.HTTPConfig.ForceHTTPSCertificateRenewal || 
			(tlsCert == "" || tlsKey == "") || 
			utils.HasAnyNewItem(localDomains, oldDomains) || 
			!CertificateIsExpiredSoon(baseMainConfig.HTTPConfig.TLSValidUntil)

	// a server that just joined a cluster does not know its zones yet: asking Let's
	// Encrypt now would order over HTTP a certificate the zone is about to provide
	zonesPending := config.HTTPConfig.HTTPSCertificateMode == utils.HTTPSCertModeList["LETSENCRYPT"] && waitForZones()

	if config.HTTPConfig.HTTPSCertificateMode == utils.HTTPSCertModeList["LETSENCRYPT"] && (len(localDomains) == 0 || zonesPending) {
		if letsEncryptNeedsRefresh {
			// every hostname is served by a zone certificate: the node's own one only backs IPs and local names
			baseMainConfig.HTTPConfig.TLSCert = selfTLSCert
			baseMainConfig.HTTPConfig.TLSKey = selfTLSKey
			baseMainConfig.HTTPConfig.TLSKeyHostsCached = []string{}
			baseMainConfig.HTTPConfig.TLSValidUntil = baseMainConfig.HTTPConfig.SelfTLSValidUntil
			utils.SetBaseMainConfig(baseMainConfig)

			tlsCert = selfTLSCert
			tlsKey = selfTLSKey
		}
	} else if config.HTTPConfig.HTTPSCertificateMode == utils.HTTPSCertModeList["LETSENCRYPT"] {
		if tlsCert == "" || tlsKey == "" || (len(baseMainConfig.HTTPConfig.TLSKeyHostsCached) == 0 && tlsCert != selfTLSCert) {
			// the self-signed certificate backs the hostnames no certificate covers,
			// and follows its own renewals
			baseMainConfig = utils.GetBaseMainConfig()
			baseMainConfig.HTTPConfig.TLSCert = selfTLSCert
			baseMainConfig.HTTPConfig.TLSKey = selfTLSKey
			baseMainConfig.HTTPConfig.TLSKeyHostsCached = []string{}
			baseMainConfig.HTTPConfig.TLSValidUntil = baseMainConfig.HTTPConfig.SelfTLSValidUntil
			utils.SetBaseMainConfig(baseMainConfig)

			tlsCert = selfTLSCert
			tlsKey = selfTLSKey
		}

		// one certificate per domain, the shared one of older versions serves meanwhile
		issueLocalCerts(localDomains, forceRenewal)
		baseMainConfig = utils.GetBaseMainConfig()
		tlsCert = baseMainConfig.HTTPConfig.TLSCert
		tlsKey = baseMainConfig.HTTPConfig.TLSKey
	} else if letsEncryptNeedsRefresh && config.HTTPConfig.HTTPSCertificateMode == utils.HTTPSCertModeList["SELFSIGNED"] {
		baseMainConfig.HTTPConfig.TLSCert = HTTPConfig.SelfTLSCert
		baseMainConfig.HTTPConfig.TLSKey = HTTPConfig.SelfTLSKey
		baseMainConfig.HTTPConfig.TLSKeyHostsCached = HTTPConfig.SelfTLSKeyHostsCached
		baseMainConfig.HTTPConfig.TLSValidUntil = HTTPConfig.SelfTLSValidUntil
		utils.SetBaseMainConfig(baseMainConfig)
		utils.Log("Saved new self-signed TLS certificate")
	}
	
	// Only update serving certificates when in SELFSIGNED mode
	if config.HTTPConfig.HTTPSCertificateMode == utils.HTTPSCertModeList["SELFSIGNED"] {
			// Use the self-signed certificates for serving
			tlsCert = selfTLSCert
			tlsKey = selfTLSKey
	}

	issueZoneCerts(forceRenewal)
	loadZoneCertStore()

	// hostnames or zones may have moved with this restart
	dnsrecords.Start()
	dnsrecords.Trigger()
	baseMainConfig = utils.GetBaseMainConfig()

	if baseMainConfig.HTTPConfig.ForceHTTPSCertificateRenewal {
		baseMainConfig.HTTPConfig.ForceHTTPSCertificateRenewal = false
		utils.SetBaseMainConfig(baseMainConfig)
		utils.Log("Certificate renewal forced")
	}

	utils.Log("Initialising HTTP(S) Router and all routes")

	router := mux.NewRouter().StrictSlash(true).SkipClean(true)

	router.NotFoundHandler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/cosmos/") || strings.HasPrefix(r.URL.Path, "/cosmos-ui/") {
			cleaned := path.Clean(r.URL.Path)
			if cleaned != r.URL.Path {
				http.Redirect(w, r, cleaned, http.StatusPermanentRedirect)
				return
			}
		}
		
		utils.Warn("[NotFound] No route matched: Host=" + r.Host + " Path=" + r.URL.Path + " Method=" + r.Method)

		http.NotFound(w, r)
	})

	router.Use(utils.ClientRealIP)

	router.Use(utils.BlockBannedIPs)

	router.Use(utils.Logger)

	if config.BlockedCountries != nil && len(config.BlockedCountries) > 0 {
		router.Use(utils.BlockByCountryMiddleware(config.BlockedCountries, config.CountryBlacklistIsWhitelist))
	}

	// robots.txt
	if !config.HTTPConfig.AllowSearchEngine {
		router.HandleFunc("/robots.txt", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain")
			w.Write([]byte("User-agent: *\nDisallow: /"))
		})
	}
	
	logoAPI := router.PathPrefix("/logo").Subrouter()
	SecureAPI(logoAPI, true, true, false)
	logoAPI.HandleFunc("/", SendLogo)
	
	
	srapi := router.PathPrefix("/cosmos").Subrouter()
	srapi.Use(utils.ContentTypeMiddleware("application/json"))

	srapiStrict := router.PathPrefix("/cosmos").Subrouter()
	srapiStrict.Use(utils.ContentTypeMiddleware("application/json"))
	
	srapiStrict.HandleFunc("/api/login", user.UserLogin)
	srapiStrict.HandleFunc("/api/sudo", user.UserSudo)
	srapiStrict.HandleFunc("/api/password-reset", user.ResetPassword)
	srapiStrict.HandleFunc("/api/mfa", user.API2FA)
	srapiStrict.HandleFunc("/api/register", user.UserRegister)
	srapiStrict.HandleFunc("/api/newInstall", NewInstallRoute)
	srapiStrict.HandleFunc("/api/setup", SetupRoute)
	srapiStrict.HandleFunc("/api/setup-join", SetupJoinRoute)
	srapi.HandleFunc("/api/status", StatusRoute)
	srapi.HandleFunc("/api/can-send-email", CanSendEmail)
	srapi.HandleFunc("/api/logout", user.UserLogout)
	srapi.HandleFunc("/api/dns", GetDNSRoute)
	srapi.HandleFunc("/api/dns-check", CheckDNSRoute)
	srapi.HandleFunc("/api/favicon", GetFavicon)
	srapi.HandleFunc("/api/me", user.Me)
	srapi.HandleFunc("/api/dashboard", configapi.DashboardApiGet)

	srapi.HandleFunc("/api/terminal/{route}", HostTerminalRoute)
	// CI webhooks: signed by the provider, verified in the handler.
	srapi.HandleFunc("/api/constellation/ci/hooks/{name}", constellation.CIWebhookRoute)
	
	srapiAdmin := router.PathPrefix("/cosmos").Subrouter()
	srapiAdmin.Use(utils.ContentTypeMiddleware("application/json"))

	srapiAdmin.HandleFunc("/api/restart-server", restartHostMachineRoute)
	srapiAdmin.HandleFunc("/_logs", LogsRoute)
	srapiAdmin.HandleFunc("/api/force-server-update", ForceUpdateRoute)
	srapiAdmin.HandleFunc("/api/config", configapi.ConfigRoute)
	srapiAdmin.HandleFunc("/api/config/dns", configapi.ConfigApiDNS)
	srapiAdmin.HandleFunc("/api/zones/{zone}", configapi.ZonesIdRoute)
	srapiAdmin.HandleFunc("/api/zones", configapi.ZonesRoute)
	srapiAdmin.HandleFunc("/api/zones-addresses", configapi.ZonesApiAddresses)
	srapiAdmin.HandleFunc("/api/_memory", MemStatusRoute)
	srapiAdmin.HandleFunc("/api/restart", configapi.ConfigApiRestart)
	
	srapiAdmin.HandleFunc("/api/invite", user.UserResendInviteLink)
	srapiAdmin.HandleFunc("/api/users/{nickname}", user.UsersIdRoute)
	srapiAdmin.HandleFunc("/api/users", user.UsersRoute)

	srapiAdmin.HandleFunc("/api/images/pull-if-missing", docker.PullImageIfMissing)
	srapiAdmin.HandleFunc("/api/images/pull", docker.PullImage)
	srapiAdmin.HandleFunc("/api/images", docker.InspectImageRoute)

	srapiAdmin.HandleFunc("/api/volume/{volumeName}", docker.DeleteVolumeRoute)
	srapiAdmin.HandleFunc("/api/volumes", docker.VolumesRoute)

	srapiAdmin.HandleFunc("/api/network/{networkID}", docker.DeleteNetworkRoute)
	srapiAdmin.HandleFunc("/api/networks", docker.NetworkRoutes)

	srapiAdmin.HandleFunc("/api/migrate-host", docker.MigrateToHostModeRoute)
	
	srapiAdmin.HandleFunc("/api/servapps/{containerId}/manage/{action}", docker.ManageContainerRoute)
	srapiAdmin.HandleFunc("/api/servapps/{containerId}/secure/{status}", docker.SecureContainerRoute)
	srapiAdmin.HandleFunc("/api/servapps/{containerId}/auto-update/{status}", docker.AutoUpdateContainerRoute)
	srapiAdmin.HandleFunc("/api/servapps/{containerId}/lazy/{status}", docker.LazyContainerRoute)
	srapiAdmin.HandleFunc("/api/servapps/{containerId}/logs", docker.GetContainerLogsRoute)
	srapiAdmin.HandleFunc("/api/servapps/{containerId}/terminal/{action}", docker.TerminalRoute)
	srapiAdmin.HandleFunc("/api/servapps/{containerId}/update", docker.UpdateContainerRoute)
	srapiAdmin.HandleFunc("/api/servapps/{containerId}/export", docker.ExportContainerRoute)
	srapiAdmin.HandleFunc("/api/servapps/{containerId}/", docker.GetContainerRoute)
	srapiAdmin.HandleFunc("/api/servapps/{containerId}/network/{networkId}", docker.NetworkContainerRoutes)
	srapiAdmin.HandleFunc("/api/servapps/{containerId}/networks", docker.NetworkContainerRoutes)
	srapiAdmin.HandleFunc("/api/servapps/{containerId}/check-update", docker.CanUpdateImageRoute)
	srapiAdmin.HandleFunc("/api/servapps", docker.ContainersRoute)
	srapiAdmin.HandleFunc("/api/docker-service", docker.CreateServiceRoute)
	
	srapiAdmin.HandleFunc("/api/markets", market.MarketGet)

	srapiAdmin.HandleFunc("/api/upload/{name}", UploadImage)
	srapiAdmin.HandleFunc("/api/image/{name}", GetImage)

	srapiAdmin.HandleFunc("/api/get-backup", configapi.BackupFileApiGet)
	srapiAdmin.HandleFunc("/api/api-tokens/{name}", configapi.APITokenIdRoute)
	srapiAdmin.HandleFunc("/api/api-tokens", configapi.APITokenRoute)

	srapiAdmin.HandleFunc("/api/routes/{name}", configapi.RoutesIdRoute)
	srapiAdmin.HandleFunc("/api/routes", configapi.RoutesRoute)

	srapiAdmin.HandleFunc("/api/openid/{id}", configapi.OpenIDIdRoute)
	srapiAdmin.HandleFunc("/api/openid", configapi.OpenIDRoute)

	srapiAdmin.HandleFunc("/api/constellation/dns/{key}", constellation.DNSEntriesIdRoute)
	srapiAdmin.HandleFunc("/api/constellation/dns", constellation.DNSEntriesRoute)
	srapiAdmin.HandleFunc("/api/constellation/devices", constellation.ConstellationAPIDevices)
	srapiAdmin.HandleFunc("/api/constellation/public-devices", constellation.DevicePublicList)
	srapiAdmin.HandleFunc("/api/constellation/devices/{id}/ping", constellation.DevicePing)
	srapiAdmin.HandleFunc("/api/constellation/restart", constellation.API_Restart)
	srapiAdmin.HandleFunc("/api/constellation/reset", constellation.API_Reset)
	srapiAdmin.HandleFunc("/api/constellation/force-reform", constellation.API_ForceReform)
	srapiAdmin.HandleFunc("/api/constellation/state", constellation.StateRoute)
	srapiAdmin.HandleFunc("/api/constellation/state/import", constellation.StateImportRoute)
	srapiAdmin.HandleFunc("/api/constellation/state/start-empty", constellation.StateStartEmptyRoute)
	srapiAdmin.HandleFunc("/api/constellation/connect", constellation.API_ConnectToExisting)
	srapiAdmin.HandleFunc("/api/constellation/create", constellation.API_NewConstellation)
	srapiAdmin.HandleFunc("/api/constellation/config", constellation.API_GetConfig)
	srapiAdmin.HandleFunc("/api/constellation/config-manual-sync", constellation.GetDeviceConfigManualSync)
	srapiAdmin.HandleFunc("/api/constellation/logs", constellation.API_GetLogs)
	srapiAdmin.HandleFunc("/api/constellation/block", constellation.DeviceBlock)
	srapiAdmin.HandleFunc("/api/constellation/ping", constellation.API_Ping)
	srapiAdmin.HandleFunc("/api/constellation/nats-status", constellation.API_NATSStatus)
	srapiAdmin.HandleFunc("/api/constellation/tunnels", constellation.TunnelList)
	srapiAdmin.HandleFunc("/api/constellation/edit-device", constellation.DeviceEdit_API)
	srapiAdmin.HandleFunc("/api/constellation/get-next-ip", constellation.API_GetNextIP)
	srapiAdmin.HandleFunc("/api/constellation/deployments", constellation.DeploymentsRoute)
	srapiAdmin.HandleFunc("/api/constellation/deployments/health", constellation.DeploymentsHealthRoute)
	srapiAdmin.HandleFunc("/api/constellation/deployments/{name}", constellation.DeploymentsIdRoute)
	srapiAdmin.HandleFunc("/api/constellation/deployments/{name}/unbroke", constellation.DeploymentsUnbrokeRoute)
	srapiAdmin.HandleFunc("/api/constellation/nodes/{name}/unbroke", constellation.NodesUnbrokeRoute)
	srapiAdmin.HandleFunc("/api/constellation/tag-nodes", constellation.TagNodesRoute)
	// Cloud Functions (Pro). Sub-resources before the {name} catch-all.
	srapiAdmin.HandleFunc("/api/constellation/function-runtimes", constellation.FunctionRuntimesRoute)
	srapiAdmin.HandleFunc("/api/constellation/functions", constellation.FunctionsRoute)
	srapiAdmin.HandleFunc("/api/constellation/functions/{name}/deploy", constellation.FunctionsDeployRoute)
	srapiAdmin.HandleFunc("/api/constellation/functions/{name}/versions", constellation.FunctionsVersionsRoute)
	srapiAdmin.HandleFunc("/api/constellation/functions/{name}/invoke", constellation.FunctionsInvokeRoute)
	srapiAdmin.HandleFunc("/api/constellation/functions/{name}", constellation.FunctionsIdRoute)

	// CI (Pro): deepest paths first. The inbound webhook is on the public
	// router below (providers call it unauthenticated; deliveries are signed).
	srapiAdmin.HandleFunc("/api/constellation/ci/projects/{name}/builds/{number}/logs", constellation.CIBuildLogsRoute)
	srapiAdmin.HandleFunc("/api/constellation/ci/projects/{name}/builds/{number}/{action}", constellation.CIBuildActionRoute)
	srapiAdmin.HandleFunc("/api/constellation/ci/projects/{name}/builds/{number}", constellation.CIBuildIdRoute)
	srapiAdmin.HandleFunc("/api/constellation/ci/projects/{name}/builds", constellation.CIBuildsRoute)
	srapiAdmin.HandleFunc("/api/constellation/ci/projects/{name}/webhook/{action}", constellation.CIProjectWebhookRoute)
	srapiAdmin.HandleFunc("/api/constellation/ci/projects/{name}/copy", constellation.CIProjectCopyRoute)
	srapiAdmin.HandleFunc("/api/constellation/ci/projects/{name}", constellation.CIProjectsIdRoute)
	srapiAdmin.HandleFunc("/api/constellation/ci/projects", constellation.CIProjectsRoute)
	srapiAdmin.HandleFunc("/api/constellation/ci/builds", constellation.CIAllBuildsRoute)
	srapiAdmin.HandleFunc("/api/constellation/ci/connections/{name}/repos", constellation.CIConnectionReposRoute)
	srapiAdmin.HandleFunc("/api/constellation/ci/connections/{name}", constellation.CIConnectionsIdRoute)
	srapiAdmin.HandleFunc("/api/constellation/ci/connections", constellation.CIConnectionsRoute)
	srapiAdmin.HandleFunc("/api/constellation/ci/detect", constellation.CIDetectRoute)
	srapiAdmin.HandleFunc("/api/constellation/ci/runners", constellation.CIRunnersRoute)
	srapiAdmin.HandleFunc("/api/constellation/databases", constellation.ManagedDBRoute)
	// Before {name}: mux matches in registration order, so "databases/restore" must precede the catch-all.
	srapiAdmin.HandleFunc("/api/constellation/databases/restore", constellation.ManagedDBRestoreRoute)
	srapiAdmin.HandleFunc("/api/constellation/databases/{name}", constellation.ManagedDBIdRoute)
	srapiAdmin.HandleFunc("/api/constellation/databases/{name}/connection", constellation.ManagedDBConnectionRoute)
	srapiAdmin.HandleFunc("/api/constellation/databases/{name}/databases", constellation.ManagedDBDatabasesRoute)
	srapiAdmin.HandleFunc("/api/constellation/databases/{name}/databases/{database}", constellation.ManagedDBDatabaseIdRoute)
	srapiAdmin.HandleFunc("/api/constellation/databases/{name}/databases/{database}/rotate", constellation.ManagedDBRotateRoute)
	srapiAdmin.HandleFunc("/api/constellation/databases/{name}/backup", constellation.ManagedDBBackupRoute)
	srapiAdmin.HandleFunc("/api/constellation/databases/{name}/backup/run", constellation.ManagedDBBackupRunRoute)
	srapiAdmin.HandleFunc("/api/constellation/databases/{name}/backup/snapshots", constellation.ManagedDBBackupSnapshotsRoute)
	srapiAdmin.HandleFunc("/api/constellation/seaweedfs", constellation.SeaweedFSRoute)
	srapiAdmin.HandleFunc("/api/constellation/seaweedfs/{name}", constellation.SeaweedFSIdRoute)
	srapiAdmin.HandleFunc("/api/constellation/seaweedfs/{name}/status", constellation.SeaweedFSStatusRoute)
	srapiAdmin.HandleFunc("/api/constellation/seaweedfs/{name}/restrict", constellation.SeaweedFSRestrictRoute)
	srapiAdmin.HandleFunc("/api/constellation/seaweedfs/{name}/route", constellation.SeaweedFSS3RouteRoute)
	srapiAdmin.HandleFunc("/api/constellation/seaweedfs/{name}/jobs", constellation.SeaweedFSJobsRoute)
	srapiAdmin.HandleFunc("/api/constellation/seaweedfs/{name}/storage", constellation.SeaweedFSStorageRoute)
	srapiAdmin.HandleFunc("/api/constellation/seaweedfs/{name}/backup", constellation.SeaweedFSBackupRoute)
	srapiAdmin.HandleFunc("/api/constellation/seaweedfs/{name}/backup/run", constellation.SeaweedFSBackupRunRoute)
	srapiAdmin.HandleFunc("/api/constellation/seaweedfs/{name}/backup/snapshots", constellation.SeaweedFSBackupSnapshotsRoute)
	srapiAdmin.HandleFunc("/api/constellation/seaweedfs/{name}/repair", constellation.SeaweedFSRepairRoute)
	srapiAdmin.HandleFunc("/api/constellation/seaweedfs/{name}/drain", constellation.SeaweedFSDrainRoute)
	srapiAdmin.HandleFunc("/api/constellation/seaweedfs/{name}/upgrade", constellation.SeaweedFSUpgradeRoute)
	srapiAdmin.HandleFunc("/api/constellation/seaweedfs/{name}/replace-master", constellation.SeaweedFSReplaceMasterRoute)

	srapiAdmin.HandleFunc("/api/constellation/registries", constellation.RegistryRoute)
	// Sub-resource routes before "{name}", same ordering rule as above.
	srapiAdmin.HandleFunc("/api/constellation/registries/{name}/settings", constellation.RegistrySettingsRoute)
	srapiAdmin.HandleFunc("/api/constellation/registries/{name}/gc", constellation.RegistryGCRoute)
	srapiAdmin.HandleFunc("/api/constellation/registries/{name}/sites/{site}/versions/{version}/download", constellation.RegistryStaticVersionDownloadRoute)
	srapiAdmin.HandleFunc("/api/constellation/registries/{name}/sites/{site}/versions/{version}", constellation.RegistryStaticVersionIdRoute)
	srapiAdmin.HandleFunc("/api/constellation/registries/{name}/sites/{site}/versions", constellation.RegistryStaticVersionsRoute)
	srapiAdmin.HandleFunc("/api/constellation/registries/{name}/sites/{site}/activate", constellation.RegistryStaticActivateRoute)
	srapiAdmin.HandleFunc("/api/constellation/registries/{name}/sites/{site}", constellation.RegistryStaticSiteIdRoute)
	srapiAdmin.HandleFunc("/api/constellation/registries/{name}/sites", constellation.RegistryStaticSitesRoute)
	srapiAdmin.HandleFunc("/api/constellation/registries/{name}/packages/{package}/versions/{version}/files/{file}", constellation.RegistryGenericFileRoute)
	srapiAdmin.HandleFunc("/api/constellation/registries/{name}/packages/{package}/versions/{version}", constellation.RegistryGenericVersionIdRoute)
	srapiAdmin.HandleFunc("/api/constellation/registries/{name}/packages/{package}/versions", constellation.RegistryGenericVersionsRoute)
	srapiAdmin.HandleFunc("/api/constellation/registries/{name}/packages/{package}", constellation.RegistryGenericPackageIdRoute)
	srapiAdmin.HandleFunc("/api/constellation/registries/{name}/packages", constellation.RegistryGenericPackagesRoute)
	srapiAdmin.HandleFunc("/api/constellation/registries/{name}/tokens", constellation.RegistryTokensRoute)
	srapiAdmin.HandleFunc("/api/constellation/registries/{name}/tokens/{tokenName}", constellation.RegistryTokenIdRoute)
	srapiAdmin.HandleFunc("/api/constellation/registries/{name}", constellation.RegistryIdRoute)

	srapiAdmin.HandleFunc("/api/events", metrics.API_ListEvents)

	srapiAdmin.HandleFunc("/api/shield/bans", proxy.API_ShieldBans)
	srapiAdmin.HandleFunc("/api/shield/unban", proxy.API_ShieldUnban)

	srapiAdmin.HandleFunc("/api/alerts/{name}", metrics.AlertsIdRoute)
	srapiAdmin.HandleFunc("/api/alerts", metrics.AlertsRoute)

	srapiAdmin.HandleFunc("/api/metrics", metrics.API_GetMetrics)
	srapiAdmin.HandleFunc("/api/reset-metrics", metrics.API_ResetMetrics)
	srapiAdmin.HandleFunc("/api/list-metrics", metrics.ListMetrics)

	srapiAdmin.HandleFunc("/api/notifications/read", utils.MarkAsRead)
	srapiAdmin.HandleFunc("/api/notifications", utils.NotifGet)

	srapiAdmin.HandleFunc("/api/cron/{name}", cron.CronConfigIdRoute)
	srapiAdmin.HandleFunc("/api/cron", cron.CronConfigRoute)

	srapiAdmin.HandleFunc("/api/listen=jobs", cron.ListJobs)
	srapiAdmin.HandleFunc("/api/jobs", cron.ListJobs)
	srapiAdmin.HandleFunc("/api/jobs/stop", cron.StopJobRoute)
	srapiAdmin.HandleFunc("/api/jobs/run", cron.RunJobRoute)
	srapiAdmin.HandleFunc("/api/jobs/get", cron.GetJobRoute)
	srapiAdmin.HandleFunc("/api/jobs/delete", cron.DeleteJobRoute)
	srapiAdmin.HandleFunc("/api/jobs/running", cron.GetRunningJobsRoute)

	srapiAdmin.HandleFunc("/api/smart-def", storage.ListSmartDef)
	srapiAdmin.HandleFunc("/api/disks", storage.ListDisksRoute)
	srapiAdmin.HandleFunc("/api/disks/format", storage.FormatDiskRoute)
	srapiAdmin.HandleFunc("/api/mounts", storage.ListMountsRoute)
	srapiAdmin.HandleFunc("/api/mount", storage.MountRoute)
	srapiAdmin.HandleFunc("/api/unmount", storage.UnmountRoute)
	srapiAdmin.HandleFunc("/api/merge", storage.MergeRoute)
	srapiAdmin.HandleFunc("/api/snapraid", storage.SNAPRaidCRUDRoute)
	srapiAdmin.HandleFunc("/api/snapraid/{name}", storage.SnapRAIDEditRoute)
	srapiAdmin.HandleFunc("/api/snapraid/{name}/{action}", storage.SnapRAIDRunRoute)
	srapiAdmin.HandleFunc("/api/rclone-restart", storage.API_Rclone_remountAll)

	// RClone API handlers (replaces RCD proxy)
	srapi.HandleFunc("/rclone/config/dump", storage.API_RClone_ConfigDump)
	srapi.HandleFunc("/rclone/config/listremotes", storage.API_RClone_ListRemotes)
	srapi.HandleFunc("/rclone/config/create", storage.API_RClone_ConfigCreate)
	srapi.HandleFunc("/rclone/config/update", storage.API_RClone_ConfigUpdate)
	srapi.HandleFunc("/rclone/config/delete", storage.API_RClone_ConfigDelete)
	srapi.HandleFunc("/rclone/config/save", storage.API_RClone_ConfigSave)
	srapi.HandleFunc("/rclone/operations/about", storage.API_RClone_OperationsAbout)
	srapi.HandleFunc("/rclone/vfs/stats", storage.API_RClone_VfsStats)
	srapi.HandleFunc("/rclone/core/stats", storage.API_RClone_CoreStats)

	srapiAdmin.HandleFunc("/api/list-dir", storage.ListDirectoryRoute)
	srapiAdmin.HandleFunc("/api/new-dir", storage.CreateFolderRoute)

	srapiAdmin.HandleFunc("/api/backups-config", backups.ListBackupConfigsRoute)
	srapiAdmin.HandleFunc("/api/backups-config/{name}", backups.GetBackupConfigRoute)
	srapiAdmin.HandleFunc("/api/backups-repository", backups.ListRepos)
	srapiAdmin.HandleFunc("/api/backups-repository/{name}/snapshots", backups.ListSnapshotsRouteFromRepo)
	srapiAdmin.HandleFunc("/api/backups/{name}/snapshots", backups.ListSnapshotsRoute)
	srapiAdmin.HandleFunc("/api/backups/{name}/{snapshot}/folders", backups.ListFoldersRoute) 
	srapiAdmin.HandleFunc("/api/backups/{name}/restore", backups.RestoreBackupRoute)
	srapiAdmin.HandleFunc("/api/backups", backups.AddBackupRoute)
	srapiAdmin.HandleFunc("/api/backups/edit", backups.EditBackupRoute)
	srapiAdmin.HandleFunc("/api/backups/{name}", backups.RemoveBackupRoute)
	srapiAdmin.HandleFunc("/api/backups/{name}/{snapshot}/forget", backups.ForgetSnapshotRoute)
	srapiAdmin.HandleFunc("/api/backups/{name}/{snapshot}/subfolder-restore-size", backups.StatsRepositorySubfolderRoute)
	srapiAdmin.HandleFunc("/api/backups/{name}/unlock", backups.UnlockRepositoryRoute)
	srapiAdmin.HandleFunc("/api/backups-repository/{name}/stats", backups.RepoStatsRoute)

	pro.RegisterRoutes(srapiAdmin)

	// srapiAdmin.HandleFunc("/api/storage/raid", storage.RaidListRoute).Methods("GET")
	// srapiAdmin.HandleFunc("/api/storage/raid", storage.RaidCreateRoute).Methods("POST")
	// srapiAdmin.HandleFunc("/api/storage/raid/{name}", storage.RaidDeleteRoute).Methods("DELETE")
	// srapiAdmin.HandleFunc("/api/storage/raid/{name}/status", storage.RaidStatusRoute).Methods("GET")
	// srapiAdmin.HandleFunc("/api/storage/raid/{name}/device", storage.RaidAddDeviceRoute).Methods("POST")
	// srapiAdmin.HandleFunc("/api/storage/raid/{name}/replace", storage.RaidReplaceDeviceRoute).Methods("POST")
	// srapiAdmin.HandleFunc("/api/storage/raid/{name}/resize", storage.RaidResizeRoute).Methods("POST")

	if utils.LoggingLevelLabels[utils.GetMainConfig().LoggingLevel] == utils.DEBUG {
		debugRouter := srapiAdmin.PathPrefix("/debug").Subrouter()
		debugRouter.Use(utils.AdminOnlyMiddleware)
		debugRouter.HandleFunc("/pprof/", pprof.Index)
		debugRouter.HandleFunc("/pprof/allocs", pprof.Cmdline)
		debugRouter.HandleFunc("/pprof/cmdline", pprof.Cmdline)
		debugRouter.HandleFunc("/pprof/profile", pprof.Profile)
		debugRouter.HandleFunc("/pprof/symbol", pprof.Symbol)
		debugRouter.HandleFunc("/pprof/trace", pprof.Trace)
		debugRouter.Handle("/pprof/goroutine", pprof.Handler("goroutine"))
		debugRouter.Handle("/pprof/heap", pprof.Handler("heap"))
		debugRouter.Handle("/pprof/threadcreate", pprof.Handler("threadcreate"))
		debugRouter.Handle("/pprof/block", pprof.Handler("block"))
	}

	srapiAdmin.Use(utils.Restrictions(config.AdminConstellationOnly, config.AdminWhitelistIPs))
	
	srapi.Use(proxy.CleanPathMiddleware)
	srapiStrict.Use(proxy.CleanPathMiddleware)
	srapiAdmin.Use(proxy.CleanPathMiddleware)

	srapi.Use(utils.SetSecurityHeaders)
	srapiStrict.Use(utils.SetSecurityHeaders)
	srapiAdmin.Use(utils.SetSecurityHeaders)

	if(!config.HTTPConfig.AcceptAllInsecureHostname) {
		srapi.Use(utils.EnsureHostname)
		srapiStrict.Use(utils.EnsureHostname)
		srapiAdmin.Use(utils.EnsureHostname)
	
		srapi.Use(utils.EnsureHostnameCosmosAPI)
		srapiStrict.Use(utils.EnsureHostnameCosmosAPI)
		srapiAdmin.Use(utils.EnsureHostnameCosmosAPI)
	}

	SecureAPI(srapiStrict, false, false, true)
	SecureAPI(srapi, false, false, false)
	SecureAPI(srapiAdmin, false, false, false)
	
	pwd, err := os.Getwd()
	if err != nil {
		utils.Fatal("Getting pwd", err)
	}
	
	utils.Log("Starting in " + pwd)
	if _, err := os.Stat(pwd + "/static"); os.IsNotExist(err) {
		utils.Fatal("Static folder not found at " + pwd + "/static", err)
	}

	// fs := http.FileServer(http.Dir(pwd + "/static"))
	uirouter := router.PathPrefix("/cosmos-ui").Subrouter()
	uirouter.Use(utils.SetSecurityHeaders)
	SecureAPI(uirouter, true, true, false)
	uirouter.PathPrefix("/").Handler(http.StripPrefix("/cosmos-ui", utils.SPAHandler(pwd + "/static")))
	
	if(!config.HTTPConfig.AcceptAllInsecureHostname) {
		uirouter.Use(utils.EnsureHostname)
	}

	OpenIDDetect := router.PathPrefix("/").Subrouter()
	SecureAPI(OpenIDDetect, true, true, false)
	authorizationserver.RegisterHandlersDetect(OpenIDDetect, srapiStrict)

	// Registry protocol endpoints: registered BEFORE BuildFromConfig so they win mux registration order (see pro.BuildRegistryRoute).
	pro.RegisterRegistryProtocolRoutes(router)

	router = proxy.BuildFromConfig(router, HTTPConfig.ProxyConfig)

	wellKnownRouter := router.PathPrefix("/").Subrouter()
	SecureAPI(wellKnownRouter, true, true, false)

	userRouter := router.PathPrefix("/oauth2").Subrouter()
	SecureAPI(userRouter, false, true, true)

	serverRouter := router.PathPrefix("/oauth2").Subrouter()
	SecureAPI(serverRouter, true, true, true)

	authorizationserver.RegisterHandlers(wellKnownRouter, userRouter, serverRouter)
	
	router.HandleFunc("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
    	http.Redirect(w, r, "/cosmos-ui/", http.StatusTemporaryRedirect)
	}))

	router.HandleFunc("/cosmos-ui", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
    	http.Redirect(w, r, "/cosmos-ui/", http.StatusTemporaryRedirect)
	}))

	return router
}

func StartServer() {
	router := InitServer()

	// start https server
	var errServ error

	for(errServ == http.ErrServerClosed || errServ == nil) {
		config := utils.GetMainConfig()
		HTTPConfig := config.HTTPConfig

		var tlsCert = HTTPConfig.TLSCert
		var tlsKey= HTTPConfig.TLSKey

		if (HTTPConfig.HTTPSCertificateMode == utils.HTTPSCertModeList["SELFSIGNED"]) {
			tlsCert = HTTPConfig.SelfTLSCert
			tlsKey = HTTPConfig.SelfTLSKey
		}

		if (
			(
				HTTPConfig.HTTPSCertificateMode == utils.HTTPSCertModeList["SELFSIGNED"] ||
				HTTPConfig.HTTPSCertificateMode == utils.HTTPSCertModeList["PROVIDED"]  ||
				HTTPConfig.HTTPSCertificateMode == utils.HTTPSCertModeList["LETSENCRYPT"]) &&
				tlsCert != "" && tlsKey != "") {
			utils.Log("TLS certificate exist, starting HTTPS servers and redirecting HTTP to HTTPS")
			errServ = startHTTPSServer(router)
		} else {
			utils.Log("TLS certificates do not exists or are disabled, starting HTTP server only")
			errServ = startHTTPServer(router)
		}
		if errServ != nil && errServ != http.ErrServerClosed {
			utils.Fatal("Listening to HTTPS", errServ)
		}

		utils.Log("HTTPS Server closed. Restarting.")
		errServ = nil
		router = InitServer()
	}
}

func RestartHTTPServer() {
	utils.LetsEncryptErrors = []string{}
	IconCache = map[string]CachedImage{}
	
	utils.Log("Restarting HTTP Server...")
	LoadConfig()

	authorizationserver.Init()

	docker.BootstrapAllContainersFromTags()

	go func() {
		if HTTPServer2 != nil {
			HTTPServer2.Shutdown(context.Background())
		}
		HTTPServer.Shutdown(context.Background())
	}()

	utils.Log("HTTPServer shutdown.")
}
