package apps

import (
	"context"
	"path/filepath"
	"sort"
	"strings"

	"github.com/boystyle2010/appmanager-pro/go/internal/db"
	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/policy"
)

func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case string:
		return x != ""
	case int64:
		return x != 0
	case float64:
		return x != 0
	case bool:
		return x
	case []byte:
		return len(x) > 0
	}
	return true
}

// str = str(row.get(k) or "").
func str(r db.Row, k string) string {
	if r == nil || !truthy(r[k]) {
		return ""
	}
	return r.Str(k)
}

func rowsBy(rows []db.Row) map[string]db.Row {
	out := map[string]db.Row{}
	for _, r := range rows {
		out[r.Str("container_name")] = r
	}
	return out
}

// parseChannels = _parse_channels(): danh sách kênh lưu dạng JSON (giữ thứ tự khoá); sai → [].
func parseChannels(raw string) []any {
	if raw == "" {
		return []any{}
	}
	v, err := jsonx.Loads([]byte(raw))
	if err != nil {
		return []any{}
	}
	if a, ok := v.([]any); ok {
		return a
	}
	return []any{}
}

func strSlice(xs []string) []any {
	out := make([]any, len(xs))
	for i, x := range xs {
		out[i] = x
	}
	return out
}

// ListAll = list_all_apps(include_cache).
func (s *Service) ListAll(ctx context.Context, includeCache bool) (*List, error) {
	metaMap := LoadCasaOSMetadata(s.CasaOSAppsDir)
	_, casaErr := filepathStat(s.CasaOSAppsDir)
	cacheMap, prefsMap := map[string]db.Row{}, map[string]db.Row{}
	if includeCache {
		rows, err := s.DB.QueryRows("SELECT * FROM update_cache")
		if err != nil {
			return nil, err
		}
		cacheMap = rowsBy(rows)
		if rows, err = s.DB.QueryRows("SELECT * FROM app_prefs"); err != nil {
			return nil, err
		}
		prefsMap = rowsBy(rows)
	}
	containers, err := s.Docker.Containers(ctx, true)
	if err != nil {
		return nil, err
	}
	portainerRoot := PortainerComposeRoot(containers)
	imageCache := map[string]docker.Obj{}
	now := s.Now()
	var items []*App
	for _, c := range containers {
		config, state, net := docker.M(c, "Config"), docker.M(c, "State"), docker.M(c, "NetworkSettings")
		labels := docker.Labels(docker.M(config, "Labels"))
		name, fullID, shortID := docker.Name(c), docker.S(c, "Id"), docker.ShortID(c)
		imgID := docker.S(c, "Image")
		img, seen := imageCache[imgID]
		if !seen && imgID != "" {
			if o, err := s.Docker.InspectImage(ctx, imgID); err == nil {
				img = o
			}
			imageCache[imgID] = img
		}
		var imageTags []string
		imageLabels := map[string]string{}
		imageID := ""
		if img != nil {
			imageTags = docker.ImageTags(img)
			imageLabels = docker.Labels(docker.M(docker.M(img, "Config"), "Labels"))
			imageID = docker.S(img, "Id")
		}
		imageRef := docker.S(config, "Image")
		if imageRef == "" {
			if len(imageTags) > 0 {
				imageRef = imageTags[0]
			} else if img != nil {
				imageRef = docker.ImageShortID(img)
			}
		}
		project := strings.ToLower(labels["com.docker.compose.project"])
		workingDir := labels["com.docker.compose.project.working_dir"]
		configFiles := labels["com.docker.compose.project.config_files"]
		service := labels["com.docker.compose.service"]

		origin := provenance{labels: labels, imageLabels: imageLabels, imageKnown: img != nil, refs: append([]string{imageRef}, imageTags...)}
		if rd, ok := img["RepoDigests"].([]any); ok {
			for _, x := range rd {
				if d, _ := x.(string); d != "" {
					origin.refs = append(origin.refs, d)
				}
			}
		}
		foreign := "" // nhãn chỉ tới một file có thật nhưng không phải của container này (FIX-42)
		metaOnly := false
		var meta *Meta
		if project != "" {
			if meta = metaMap[workingDir]; meta == nil {
				if meta = metaMap[project]; meta == nil {
					meta = metaMap[strings.ToLower(name)]
				}
			}
			if meta != nil && !s.owns(origin, service, meta.ComposePath) {
				if origin.byCompose() { // app compose thật chạy từ file khác: vẫn lấy tên / icon CasaOS, không dùng file
					metaOnly = true
				} else {
					meta, foreign = nil, meta.ComposePath
				}
			}
		}
		isSelf := strings.HasPrefix(fullID, s.Hostname) || shortID == s.Hostname || strings.ToLower(name) == "appmanager-pro"
		source := "docker"
		if meta != nil {
			source = "casaos"
		}
		isMain := meta == nil || service == "" || service == meta.MainService
		title, icon := name, ""
		if meta != nil {
			icon = meta.Icon
			if isMain {
				title = meta.Title
			} else {
				title = meta.Title + " (" + service + ")"
			}
		}
		if isSelf {
			if icon == "" {
				icon = "/assets/icon.png"
			}
			if strings.ToLower(title) == "appmanager-pro" {
				title = "AppManager Pro"
			}
		}
		portMap := ""
		if meta != nil && isMain {
			portMap = meta.PortMap
		}
		if portMap == "" {
			portMap = firstHostPort(docker.M(net, "Ports"))
		}
		scheme, indexPath, category := "http", "/", "Docker"
		if meta != nil {
			scheme, indexPath, category = meta.Scheme, meta.Index, meta.Category
		}
		portainerStack := false
		if portainerRoot != "" && (strings.HasPrefix(workingDir+"/", PortainerPrefix) || strings.HasPrefix(configFiles, PortainerPrefix)) {
			workingDir = TranslatePortainerPath(workingDir, portainerRoot)
			var parts []string
			for _, x := range strings.Split(configFiles, ",") {
				if x = strings.TrimSpace(x); x != "" {
					parts = append(parts, TranslatePortainerPath(x, portainerRoot))
				}
			}
			configFiles = strings.Join(parts, ",")
			portainerStack = true
		}
		composePath, missing := "", ""
		var files []string
		if strings.Contains(configFiles, ",") && isFile(configFiles) {
			files = []string{configFiles} // một file mà tên có dấu phẩy
		} else {
			for _, x := range strings.Split(configFiles, ",") {
				if x = strings.TrimSpace(x); x != "" {
					files = append(files, x)
				}
			}
		}
		var set composeSet
		if len(files) > 1 {
			for _, f := range files {
				if !isFile(f) {
					missing = f
					break
				}
			}
			set = composeSet{files: files, project: labels["com.docker.compose.project"], folder: workingDir, portainer: portainerStack}
			if set.project == "" {
				set.project = project
			}
			if set.folder == "" {
				set.folder = filepath.Dir(files[0])
			}
			if missing != "" {
				set.problem = missing + " cannot be read"
			} else if composePath = s.pick(origin, service, files); composePath == "" {
				foreign = files[0]
				set.problem = "they do not match this container"
			}
		} else if len(files) == 1 && isFile(files[0]) {
			if s.owns(origin, service, files[0]) {
				composePath = files[0]
			} else {
				foreign = files[0]
			}
		}
		s.projMu.Lock()
		if set.files != nil {
			if s.composeSets == nil {
				s.composeSets = map[string]composeSet{}
			}
			s.composeSets[name] = set
		} else {
			delete(s.composeSets, name)
		}
		s.projMu.Unlock()
		// Nhiều file mà thiếu / không khớp: không thử file khác, chạy lại bằng một file sẽ mất cấu hình của các file còn lại
		if composePath == "" && workingDir != "" && len(files) < 2 {
			for _, cand := range []string{"docker-compose.yml", "docker-compose.yaml", "compose.yml", "compose.yaml"} {
				if p := filepath.Join(workingDir, cand); isFile(p) {
					if s.owns(origin, service, p) {
						composePath = p
					} else {
						foreign = p
					}
					break
				}
			}
		}
		if composePath == "" && meta != nil && !metaOnly && len(files) < 2 {
			composePath = meta.ComposePath
		}
		if composePath != "" && portainerStack && project != "" {
			pn := labels["com.docker.compose.project"]
			if pn == "" {
				pn = project
			}
			s.projMu.Lock()
			s.ComposeProjects[composePath] = pn
			s.projMu.Unlock()
		}
		manage := ManageKind(labels)
		if manage == "helper" || strings.HasSuffix(name, "-amp-old") {
			continue
		}
		issue, expected, mount := "", "", ""
		_, statErr := filepathStat(composePath)
		hasCompose := composePath != "" && statErr == nil
		autoRemove, _ := docker.M(c, "HostConfig")["AutoRemove"].(bool)
		switch {
		case manage == "run" && !hasCompose && autoRemove:
			manage, issue = "external", "autoremove"
		case manage == "run" && !hasCompose:
		case manage == "external":
			issue = "external"
		case !hasCompose && missing != "":
			issue, expected, mount = ComposeHint("", missing, portainerRoot)
		case !hasCompose && foreign != "":
			issue, expected = "mismatch", foreign
		case !hasCompose:
			issue, expected, mount = ComposeHint(labels["com.docker.compose.project.working_dir"],
				labels["com.docker.compose.project.config_files"], portainerRoot)
		}
		sourceURL := imageLabels["org.opencontainers.image.source"]
		if sourceURL == "" {
			sourceURL = imageLabels["org.opencontainers.image.url"]
		}
		if sourceURL == "" {
			sourceURL = labels["org.opencontainers.image.source"]
		}
		if sourceURL == "" && meta != nil {
			sourceURL = meta.SourceHint
		}
		digests := []string{}
		if img != nil {
			digests = localDigests(img)
		}
		version := DetectRealVersion(imageTags, labels, imageLabels)
		if isSelf && (version == "latest" || version == "") {
			version = "v" + s.Version
		}
		cached, pref := cacheMap[name], prefsMap[name]
		cachedVer := str(cached, "current_version")
		if GenericVersions[strings.ToLower(version)] && !GenericVersions[strings.ToLower(cachedVer)] &&
			!UbuntuReleaseRe.MatchString(cachedVer) && len(digests) > 0 && contains(digests, cached.Str("local_digest")) && cached != nil {
			version = cachedVer
		}
		remoteDigest, targetTag := str(cached, "remote_digest"), str(cached, "target_tag")
		skipToken := remoteDigest
		if skipToken == "" {
			skipToken = targetTag
		}
		cachedLocal, curLocal := str(cached, "local_digest"), ""
		if len(digests) > 0 {
			curLocal = digests[0]
		}
		alreadyUpdated := (remoteDigest != "" && contains(digests, remoteDigest)) ||
			(cachedLocal != "" && curLocal != "" && cachedLocal != curLocal)
		rawHasUpdate := cached != nil && truthy(cached["has_update"]) && !alreadyUpdated
		isSkipped := rawHasUpdate && skipToken != "" && pref != nil && pref.Str("skipped_digest") == skipToken
		hasUpdate := rawHasUpdate && !isSkipped
		mounts, _ := c["Mounts"].([]any)
		appdata := s.detectAppDataPath(mounts, project, name)
		status := docker.S(state, "Status")
		if status == "" {
			status = "unknown"
		}
		pol := policy.Of(str(pref, "policy"))
		var hold any
		if hasUpdate && pref != nil && truthy(pref["auto_update"]) {
			if h := policy.HoldReason(pol, cachedVer, str(cached, "remote_version"), str(cached, "first_seen"), now); h != nil {
				hold = h
			}
		}
		imageTag := "latest"
		if last := imageRef[strings.LastIndex(imageRef, "/")+1:]; strings.Contains(last, ":") {
			imageTag = strings.SplitN(last, ":", 2)[1]
		}
		localDigest := curLocal
		if localDigest == "" {
			localDigest = cachedLocal
		}
		srcURL := str(pref, "custom_repo")
		if srcURL == "" {
			srcURL = str(cached, "source_url")
		}
		if srcURL == "" {
			srcURL = sourceURL
		}
		var composeFiles []string
		if hasCompose && len(files) > 1 {
			composeFiles = files
		}
		manageOut := manage
		if hasCompose {
			manageOut = "compose"
		}
		a := &App{Name: name, ID: shortID, Title: title, Status: status, Source: source, ComposePath: composePath,
			CheckedAt: str(cached, "checked_at"), HasUpdate: hasUpdate}
		a.Ordered = jsonx.Ordered{
			{Key: "id", Val: shortID}, {Key: "full_id", Val: fullID}, {Key: "name", Val: name}, {Key: "title", Val: title},
			{Key: "icon", Val: icon}, {Key: "source", Val: source}, {Key: "category", Val: category}, {Key: "status", Val: status},
			{Key: "uptime", Val: parseUptime(docker.S(state, "StartedAt"), status, now)}, {Key: "image", Val: imageRef},
			{Key: "image_id", Val: imageID}, {Key: "version", Val: version}, {Key: "local_digests", Val: strSlice(digests)},
			{Key: "port_map", Val: portMap}, {Key: "scheme", Val: scheme}, {Key: "index", Val: indexPath},
			{Key: "compose_path", Val: composePath}, {Key: "compose_files", Val: strSlice(composeFiles)}, {Key: "appdata_path", Val: appdata},
			{Key: "can_update", Val: hasCompose || manage == "run"}, {Key: "can_edit", Val: hasCompose || manage == "run"},
			{Key: "manage", Val: manageOut}, {Key: "compose_issue", Val: issue}, {Key: "compose_expected", Val: expected},
			{Key: "compose_mount", Val: mount}, {Key: "portainer_stack", Val: portainerStack}, {Key: "project", Val: project},
			{Key: "service", Val: service}, {Key: "source_url", Val: srcURL}, {Key: "custom_repo", Val: str(pref, "custom_repo")},
			{Key: "auto_update", Val: pref != nil && truthy(pref["auto_update"])}, {Key: "policy", Val: pol.JSON()},
			{Key: "auto_hold", Val: hold}, {Key: "is_self", Val: isSelf}, {Key: "has_update", Val: hasUpdate},
			{Key: "raw_has_update", Val: rawHasUpdate}, {Key: "is_skipped", Val: isSkipped}, {Key: "skip_token", Val: skipToken},
			{Key: "remote_version", Val: str(cached, "remote_version")}, {Key: "channels", Val: parseChannels(str(cached, "channels"))},
			{Key: "image_tag", Val: imageTag}, {Key: "target_tag", Val: targetTag}, {Key: "remote_digest", Val: remoteDigest},
			{Key: "local_digest", Val: localDigest}, {Key: "checked_at", Val: str(cached, "checked_at")},
			{Key: "update_error", Val: str(cached, "error")}, {Key: "release_tag", Val: str(cached, "release_tag")},
			{Key: "release_url", Val: str(cached, "release_url")}, {Key: "published_at", Val: str(cached, "published_at")},
			{Key: "has_changelog", Val: truthy(cached["changelog"])},
		}
		items = append(items, a)
	}
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.HasUpdate != b.HasUpdate {
			return a.HasUpdate
		}
		if (a.Status == "running") != (b.Status == "running") {
			return a.Status == "running"
		}
		if (a.Source == "casaos") != (b.Source == "casaos") {
			return a.Source == "casaos"
		}
		return strings.ToLower(a.Title) < strings.ToLower(b.Title)
	})
	l := &List{Environment: "docker", Apps: items}
	if casaErr == nil {
		l.Environment = "casaos"
	}
	var running, casa, ups int
	for _, a := range items {
		if a.CheckedAt > l.LastChecked {
			l.LastChecked = a.CheckedAt
		}
		if a.Status == "running" {
			running++
		}
		if a.Source == "casaos" {
			casa++
		}
		if a.HasUpdate {
			ups++
		}
	}
	l.Summary = jsonx.Ordered{{Key: "total", Val: len(items)}, {Key: "running", Val: running}, {Key: "stopped", Val: len(items) - running},
		{Key: "casaos", Val: casa}, {Key: "docker", Val: len(items) - casa}, {Key: "updates", Val: ups}}
	return l, nil
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

// ByName = get_app_by_name(): theo tên container hoặc id ngắn.
func (s *Service) ByName(ctx context.Context, name string) (*App, error) {
	l, err := s.ListAll(ctx, true)
	if err != nil {
		return nil, err
	}
	for _, a := range l.Apps {
		if a.Name == name || a.ID == name {
			return a, nil
		}
	}
	return nil, nil
}
