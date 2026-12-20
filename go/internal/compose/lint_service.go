package compose

import (
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

func nameParams(name string) jsonx.Ordered { return jsonx.Ordered{{Key: "name", Val: name}} }

func has(node *yaml.Node, key string) bool {
	_, ok := get(node, key)
	return ok
}

// service = _Linter.service().
func (l *linter) service(se entry, svcs *yaml.Node) {
	name, svc := se.key, se.v
	where := "service '" + name + "'"
	if isNull(svc) {
		line, col := keyPos(svcs, se)
		l.add(line, col, runeLen(name), "empty_service", "Service '"+name+"' is empty.", "", nameParams(name), nil)
		return
	}
	if !isMap(svc) {
		line, col := keyPos(svcs, se)
		l.add(line, col, runeLen(name), "not_map", "Service '"+name+"' must be a mapping (key: value lines).", "", nameParams(name), nil)
		return
	}
	l.keys(svc, ServiceKeys, where)
	typo := false
	for _, e := range entries(svc) {
		if len(pyx.GetCloseMatches(e.key, []string{"image", "build"}, 1, 0.75)) > 0 {
			typo = true
		}
	}
	if !has(svc, "image") && !has(svc, "build") && !has(svc, "extends") && !typo {
		line, col := keyPos(svcs, se)
		l.add(line, col, runeLen(name), "no_image", "Service '"+name+"' needs an 'image' (or 'build').", "", nameParams(name), nil)
	}
	if v, ok := get(svc, "restart"); ok && !onFailureRe.MatchString(pyStr(v)) {
		l.choice(svc, "restart", RestartValues)
	}
	if v, ok := get(svc, "pull_policy"); ok && !strings.HasPrefix(pyStr(v), "every_") {
		l.choice(svc, "pull_policy", PullPolicies)
	}
	if ports, _ := get(svc, "ports"); isSeq(ports) {
		l.ports(name, res(ports))
	}
	if vols, _ := get(svc, "volumes"); isSeq(vols) {
		for _, v := range res(vols).Content {
			if isMap(v) {
				l.keys(v, VolumeKeys, "volumes of '"+name+"'")
			}
		}
	}
	env, _ := get(svc, "environment")
	switch {
	case isMap(env):
		for _, e := range entries(env) {
			if isMap(e.v) || isSeq(e.v) {
				line, col := keyPos(res(env), e)
				l.add(line, col, runeLen(e.key), "env_nested", "Environment variable '"+e.key+"' must have a single value.", "",
					jsonx.Ordered{{Key: "key", Val: e.key}}, nil)
			}
		}
	case isSeq(env):
		for _, item := range res(env).Content {
			if isMap(item) || isSeq(item) {
				line, col := pos(item)
				text := pyx.Strip(string(l.line(line)))
				l.add(line, col, runeLen(text), "env_item", "In a list, write variables as KEY=value.", "", nil, nil)
			}
		}
	}
	sub := func(key string) *yaml.Node { v, _ := get(svc, key); return v }
	l.keys(sub("healthcheck"), HealthKeys, "healthcheck of '"+name+"'")
	l.keys(sub("logging"), LoggingKeys, "logging of '"+name+"'")
	l.keys(sub("build"), BuildKeys, "build of '"+name+"'")
	l.keys(sub("deploy"), DeployKeys, "deploy of '"+name+"'")
	l.dependsOn(name, sub("depends_on"), svcs)
	if nets := sub("networks"); isMap(nets) {
		for _, e := range entries(nets) {
			l.keys(e.v, SvcNetKeys, "networks of '"+name+"'")
		}
	}
}

func (l *linter) ports(name string, ports *yaml.Node) {
	for _, p := range ports.Content {
		switch {
		case isMap(p):
			l.keys(p, PortKeys, "ports of '"+name+"'")
			if !has(p, "target") {
				line, col := pos(p)
				l.add(line, col, 1, "port_target", "A port needs 'target' (the port inside the container).", "", nil, nil)
			}
			l.portNumber(res(p), "target")
			l.portNumber(res(p), "published")
			if has(p, "protocol") {
				l.choice(res(p), "protocol", Protocols)
			}
		case !isNull(p) && !isSeq(p) && !isBool(p):
			sval := pyStr(p)
			if strings.Contains(sval, "$") {
				continue
			}
			m := shortPortRe.FindStringSubmatch(pyx.Strip(sval))
			bad := m == nil
			if !bad {
				for _, x := range m[1:5] {
					if x != "" && !portOK(x) {
						bad = true
					}
				}
				if m[5] != "" && !contains(Protocols, m[5]) {
					bad = true
				}
			}
			if bad {
				line, col := pos(p)
				l.add(line, col, l.valueLen(line, col, sval), "bad_port_short",
					"'"+sval+"' is not a valid port mapping (e.g. \"8080:80\" or \"8080:80/udp\").", "", jsonx.Ordered{{Key: "value", Val: sval}}, nil)
			}
		}
	}
}

func (l *linter) dependsOn(name string, deps, svcs *yaml.Node) {
	var others []string
	switch {
	case isMap(deps):
		for _, e := range entries(deps) {
			l.keys(e.v, DependsKeys, "depends_on of '"+name+"'")
			if isMap(e.v) && has(e.v, "condition") {
				l.choice(e.v, "condition", Conditions)
			}
			others = append(others, e.key)
		}
	case isSeq(deps):
		for _, x := range res(deps).Content {
			others = append(others, pyStr(x))
		}
	}
	for _, other := range others {
		if has(svcs, other) {
			continue
		}
		line, col := pos(deps)
		if isMap(deps) {
			for _, e := range entries(deps) {
				if e.key == other {
					line, col = keyPos(res(deps), e)
				}
			}
		} else {
			for _, x := range res(deps).Content {
				if pyStr(x) == other {
					line, col = pos(x)
				}
			}
		}
		l.add(line, col, runeLen(other), "unknown_service", "depends_on: there is no service '"+other+"' in this file.", "warning",
			nameParams(other), nil)
	}
}

// run = _Linter.run().
func (l *linter) run(data *yaml.Node) {
	if isNull(data) {
		l.add(1, 1, 1, "empty", "The file is empty.", "", nil, nil)
		return
	}
	if !isMap(data) {
		n := 1
		if len(l.lines) > 0 {
			n = len(l.lines[0])
		}
		l.add(1, 1, n, "not_map", "A compose file must be a mapping (key: value lines).", "", nameParams(""), nil)
		return
	}
	l.keys(data, TopKeys, "the top level")
	se, ok := entryOf(data, "services")
	switch {
	case !ok:
		l.add(1, 1, 1, "no_services", "The file needs a 'services:' section.", "", nil, nil)
	case !isMap(se.v) || len(entries(se.v)) == 0:
		line, col := keyPos(res(data), se)
		l.add(line, col, 8, "no_services", "The file needs a 'services:' section.", "", nil, nil)
	default:
		for _, e := range entries(se.v) {
			l.service(e, res(se.v))
		}
	}
	for _, kv := range []struct {
		key     string
		allowed []string
	}{{"networks", NetworkKeys}, {"volumes", VolumeTopKeys}} {
		if block, _ := get(data, kv.key); isMap(block) {
			for _, e := range entries(block) {
				l.keys(e.v, kv.allowed, "top-level "+kv.key)
			}
		}
	}
}
