package main

import (
	"crypto/tls"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/fabiang/go-zabbix"
	"github.com/samber/lo"
)

var triggerSeverity = map[string]int{
	"unknown":     zabbix.TriggerSeverityNotClassified,
	"information": zabbix.TriggerSeverityInformation,
	"warning":     zabbix.TriggerSeverityWarning,
	"average":     zabbix.TriggerSeverityAverage,
	"high":        zabbix.TriggerSeverityHigh,
	"critical":    zabbix.TriggerSeverityDisaster,
}

var hostAvailability = map[string]int{
	"UNKNOWN":     zabbix.HostInterfaceAvailabilityUnknown,
	"AVAILABLE":   zabbix.HostInterfaceAvailabilityAvailable,
	"UNAVAILABLE": zabbix.HostInterfaceAvailabilityUnavailable,
}

type zabbixmonItem struct {
	Host        string `json:"host"`
	Status      string `json:"status"`
	Description string `json:"desc"`
	Time        string `json:"time"`
	Ack         bool   `json:"ack"`
	Url         string `json:"url"`
}

// getSession authenticates to the zabbix server
func getSession(server string, username string, password string, insecure bool) (*zabbix.Session, error) {
	client := &http.Client{
		// bound every api call so a hung server cannot freeze the app
		Timeout: 30 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				InsecureSkipVerify: insecure,
			},
		},
	}
	session, err := zabbix.CreateClient(server+"/api_jsonrpc.php").
		WithHTTPClient(client).
		WithCredentials(username, password).
		Connect()
	if err != nil {
		return nil, fmt.Errorf("cannot authenticate: %w", err)
	}

	return session, nil
}

func getTriggers(zapi *zabbix.Session, minSeverity string) (triggerItemsUnack, triggerItemsAck []zabbixmonItem, err error) {
	server := zapi.URL[:strings.LastIndex(zapi.URL, "/")]

	// query triggers with unresolved problems
	triggerParams := zabbix.TriggerGetParams{
		GetParameters: zabbix.GetParameters{
			Filter:       map[string]interface{}{"value": 1},
			OutputFields: []string{"triggerid", "description", "priority", "value"},
			SortField:    []string{"priority", "lastchange"},
			SortOrder:    zabbix.SortOrderDescending,
		},
		ActiveOnly:        true,
		MonitoredOnly:     true,
		SelectHosts:       []string{"host"},
		SelectLastEvent:   "extend",
		ExpandDescription: true,
		MinSeverity:       triggerSeverity[minSeverity],
	}
	triggers, err := zapi.GetTriggers(triggerParams)
	if err != nil {
		return nil, nil, fmt.Errorf("cannot get triggers: %w", err)
	}
	slog.Debug(
		"",
		slog.String("type", "triggers_raw"),
		slog.String("scope", "all"),
		slog.String("triggers", fmt.Sprintf("%#v", triggers)),
	)

	// ensure we only have currently in problem state, skipping triggers without last event
	triggers = lo.Filter(triggers, func(x zabbix.Trigger, _ int) bool {
		return x.LastEvent != nil && x.LastEvent.Value == 1
	})

	// transform triggers into structured items
	severity := lo.Invert(triggerSeverity)
	triggerItemsAll := lo.FilterMap(triggers, func(x zabbix.Trigger, _ int) (zabbixmonItem, bool) {
		if len(x.Hosts) == 0 {
			return zabbixmonItem{}, false
		}
		return zabbixmonItem{
			Host:        x.Hosts[0].Hostname,
			Status:      strings.ToUpper(severity[x.Severity]),
			Description: x.Description,
			Time:        time.Time(x.LastEvent.Timestamp).Format("2006-01-02 15:04"),
			Ack:         bool(x.LastEvent.Acknowledged),
			Url:         fmt.Sprintf("%s/tr_events.php?triggerid=%s&eventid=%s", server, x.TriggerID, x.LastEvent.EventID),
		}, true
	})
	slog.Debug(
		"",
		slog.String("type", "triggers"),
		slog.String("scope", "all"),
		slog.String("items", fmt.Sprintf("%#v", triggerItemsAll)),
	)

	// filter unacknowledged items
	triggerItemsUnack = lo.Filter(triggerItemsAll, func(x zabbixmonItem, _ int) bool { return !x.Ack })
	slog.Debug(
		"",
		slog.String("type", "triggers"),
		slog.String("scope", "unack"),
		slog.String("items", fmt.Sprintf("%#v", triggerItemsUnack)),
	)

	// filter acknowledged items
	triggerItemsAck = lo.Filter(triggerItemsAll, func(x zabbixmonItem, _ int) bool { return x.Ack })
	slog.Debug(
		"",
		slog.String("type", "triggers"),
		slog.String("scope", "ack"),
		slog.String("items", fmt.Sprintf("%#v", triggerItemsAck)),
	)

	return triggerItemsUnack, triggerItemsAck, nil
}

func getHosts(zapi *zabbix.Session) (hostItemsUnavailable, hostItemsUnknown []zabbixmonItem, err error) {
	server := zapi.URL[:strings.LastIndex(zapi.URL, "/")]

	// query hosts with problems
	hostParams := zabbix.HostGetParams{
		GetParameters: zabbix.GetParameters{
			Filter:       map[string]interface{}{"available": []int{hostAvailability["UNKNOWN"], hostAvailability["UNAVAILABLE"]}},
			OutputFields: []string{"hostid", "host", "available"},
		},
	}
	hosts, err := zapi.GetHosts(hostParams)
	if err != nil {
		return nil, nil, fmt.Errorf("cannot get hosts: %w", err)
	}
	slog.Debug(
		"",
		slog.String("type", "hosts_raw"),
		slog.String("scope", "all"),
		slog.String("items", fmt.Sprintf("%#v", hosts)),
	)

	// transform hosts into structured items
	availability := lo.Invert(hostAvailability)
	hostItemsAll := lo.Map(hosts, func(x zabbix.Host, _ int) zabbixmonItem {
		return zabbixmonItem{
			Host:        x.Hostname,
			Status:      availability[x.Available],
			Description: fmt.Sprintf("Host in %s state", availability[x.Available]),
			Time:        "-",
			Ack:         false,
			Url:         fmt.Sprintf("%s/hostinventories.php?hostid=%s", server, x.HostID),
		}
	})
	slog.Debug(
		"",
		slog.String("type", "hosts"),
		slog.String("scope", "all"),
		slog.String("items", fmt.Sprintf("%#v", hostItemsAll)),
	)

	// filter unavailable items
	hostItemsUnavailable = lo.Filter(hostItemsAll, func(x zabbixmonItem, _ int) bool { return x.Status == "UNAVAILABLE" })
	slog.Debug(
		"",
		slog.String("type", "hosts"),
		slog.String("scope", "unavailable"),
		slog.String("items", fmt.Sprintf("%#v", hostItemsUnavailable)),
	)

	// filter unknown items
	hostItemsUnknown = lo.Filter(hostItemsAll, func(x zabbixmonItem, _ int) bool { return x.Status == "UNKNOWN" })
	slog.Debug(
		"",
		slog.String("type", "hosts"),
		slog.String("scope", "unknown"),
		slog.String("items", fmt.Sprintf("%#v", hostItemsUnknown)),
	)

	return hostItemsUnavailable, hostItemsUnknown, nil
}

func getItems(zapi *zabbix.Session, itemTypes []string, minSeverity string, grep string) ([]zabbixmonItem, error) {
	var items []zabbixmonItem

	// get triggers
	triggerItemsUnack, triggerItemsAck, err := getTriggers(zapi, minSeverity)
	if err != nil {
		return nil, err
	}
	if lo.Contains(itemTypes, "unack") {
		items = append(items, triggerItemsUnack...)
	}
	if lo.Contains(itemTypes, "ack") {
		items = append(items, triggerItemsAck...)
	}

	// get hosts
	hostItemsUnavailable, hostItemsUnknown, err := getHosts(zapi)
	if err != nil {
		return nil, err
	}
	if lo.Contains(itemTypes, "down") {
		items = append(items, hostItemsUnavailable...)
	}
	if lo.Contains(itemTypes, "unknown") {
		items = append(items, hostItemsUnknown...)
	}

	items = filterByHostname(items, grep)

	return items, nil
}

// filterByHostname keeps items whose host matches the grep pattern, all items when the pattern is empty
func filterByHostname(items []zabbixmonItem, grep string) []zabbixmonItem {
	if grep == "" {
		return items
	}
	// the pattern is validated at startup in initConfig
	hostRegexp := regexp.MustCompile(grep)
	return lo.Filter(items, func(x zabbixmonItem, _ int) bool {
		return hostRegexp.MatchString(x.Host)
	})
}
