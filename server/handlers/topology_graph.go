package handlers

import (
	"fmt"
	"net"
	"net/http"
	"sort"
	"strings"

	"it-platform-server/database"
	"it-platform-server/models"

	"github.com/gin-gonic/gin"
)

// 拓扑图生成Ⅱ：从既有台账（防火墙树 / 区域挂靠 / 资产 / 区域）推断网络拓扑语义。
// 只输出节点、连线、容器与诊断，不输出坐标——布局是视图层职责。
// 约束：任何脏数据都退化为「少几条边 + 一条诊断」，绝不 panic、绝不 500。

const (
	topologyKindInternet = "internet"
	topologyKindFirewall = "firewall"
	topologyKindSwitch   = "switch"
	topologyKindHost     = "host"
	topologyKindVM       = "vm"
)

const (
	topologyEdgeBackbone = "backbone" // 互联网→边界防火墙、防火墙上下级
	topologyEdgeDownlink = "downlink" // 防火墙→区域接入交换（主干下挂）
	topologyEdgeAccess   = "access"   // 接入交换→主机
	topologyEdgeVirtual  = "virtual"  // 宿主机→虚拟机
	topologyEdgeWAN      = "wan"      // 专线/VPN 两端
)

const topologyOrphanClusterID = "region:orphan"

// topologyNode 拓扑节点。Parent 为所属容器 ID（区域框），空表示不在任何容器内。
type topologyNode struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Label    string `json:"label"`
	Sublabel string `json:"sublabel,omitempty"`
	Parent   string `json:"parent,omitempty"`
	Inferred bool   `json:"inferred,omitempty"` // 推断实体（区域接入交换），非台账资产
	Invalid  bool   `json:"invalid,omitempty"`  // 台账设备已删除
	IP       string `json:"ip,omitempty"`
	IPValid  *bool  `json:"ipValid,omitempty"` // nil=无 IP；false=无法解析
	OSName   string `json:"osName,omitempty"`
	RegionID uint   `json:"regionId,omitempty"`
}

type topologyEdge struct {
	ID         string  `json:"id"`
	Source     string  `json:"source"`
	Target     string  `json:"target"`
	Class      string  `json:"class"`
	Confidence float64 `json:"confidence"`
	Origin     string  `json:"origin"` // explicit=来自外键/关联表；inferred=依赖推断
	Label      string  `json:"label,omitempty"`
}

// topologyCluster 区域容器（网段框），本身不是节点
type topologyCluster struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Subnet        string   `json:"subnet,omitempty"`
	NetworkLevel  int      `json:"networkLevel"`
	AssetCount    int      `json:"assetCount"`
	Gateway       string   `json:"gateway,omitempty"` // 命中本段 CIDR 的上级防火墙 IP
	OwnFirewallID string   `json:"ownFirewallId,omitempty"`
	Unassigned    bool     `json:"unassigned,omitempty"` // 未挂靠任何防火墙
	Anomalies     []string `json:"anomalies,omitempty"`
}

type topologyDiagnostic struct {
	Code   string `json:"code"`
	Entity string `json:"entity"`
	Detail string `json:"detail"`
}

type topologyStats struct {
	NodeCount         int `json:"nodeCount"`
	EdgeCount         int `json:"edgeCount"`
	ClusterCount      int `json:"clusterCount"`
	InferredEdgeCount int `json:"inferredEdgeCount"`
	DiagnosticCount   int `json:"diagnosticCount"`
	WanUnlinked       int `json:"wanUnlinked"` // 有记录但关联不到台账设备的 WAN 数据（数据债）
}

type topologyGraphVO struct {
	Nodes       []topologyNode       `json:"nodes"`
	Edges       []topologyEdge       `json:"edges"`
	Clusters    []topologyCluster    `json:"clusters"`
	Diagnostics []topologyDiagnostic `json:"diagnostics"`
	Stats       topologyStats        `json:"stats"`
}

// topologySource 推断输入，与数据库解耦以便单测
type topologySource struct {
	Regions        []models.Region
	FirewallNodes  []models.FirewallNode
	RegionLinks    []models.RegionFirewall
	Assets         []models.Asset
	IPsecVPNs      []models.IPsecVpn
	DedicatedLines []models.DedicatedLine
}

// isFirewallPool 防火墙设备池区域（沿用拓扑关系配置模块的名称约定，不硬编码区域 ID）
func isFirewallPool(name string) bool {
	return strings.EqualFold(strings.TrimSpace(name), "firewall")
}

// ipInCIDR ok=false 表示 IP 或 CIDR 无法解析，调用方必须跳过该推断而不是猜测
func ipInCIDR(ipStr, cidr string) (inside bool, ok bool) {
	ip := net.ParseIP(strings.TrimSpace(ipStr))
	if ip == nil {
		return false, false
	}
	_, ipnet, err := net.ParseCIDR(strings.TrimSpace(cidr))
	if err != nil || ipnet == nil {
		return false, false
	}
	if ip4 := ip.To4(); ip4 != nil {
		return ipnet.Contains(ip4), true
	}
	return ipnet.Contains(ip), true
}

// parseHostIP 解析主机 IP。ok=false 表示无法解析；ipv4=false 表示 IPv6（不参与 CIDR 推断）
func parseHostIP(raw string) (ip net.IP, ok bool, ipv4 bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, false, false
	}
	parsed := net.ParseIP(trimmed)
	if parsed == nil {
		return nil, false, false
	}
	return parsed, true, parsed.To4() != nil
}

// firewallEffectiveParents 计算每个防火墙节点的「有效上级」，成环时在最大 ID 处断链。
// 必须保证终止：parent_id 自环或互指会让朴素的递归上溯无限循环。
func firewallEffectiveParents(nodes []models.FirewallNode, byID map[uint]*models.FirewallNode) (eff map[uint]uint, broken []uint, missing []uint) {
	eff = make(map[uint]uint, len(nodes))
	for _, n := range nodes {
		eff[n.ID] = n.ParentID
	}
	state := make(map[uint]bool, len(nodes)) // true = 已确认无环
	for _, start := range nodes {
		if state[start.ID] {
			continue
		}
		path := []uint{}
		pos := map[uint]int{}
		cur := start.ID
		for {
			node := byID[cur]
			if node == nil || state[cur] {
				break
			}
			if p, inPath := pos[cur]; inPath {
				cycle := path[p:]
				victim := cycle[0]
				for _, id := range cycle {
					if id > victim {
						victim = id
					}
				}
				eff[victim] = 0
				broken = append(broken, victim)
				break
			}
			pos[cur] = len(path)
			path = append(path, cur)
			if node.ParentID == cur {
				eff[cur] = 0
				broken = append(broken, cur)
				break
			}
			if node.ParentID == 0 {
				break
			}
			if byID[node.ParentID] == nil {
				eff[cur] = 0
				missing = append(missing, cur)
				break
			}
			cur = node.ParentID
		}
		for _, id := range path {
			state[id] = true
		}
	}
	return eff, broken, missing
}

// sortTopologyAssets 容器内排序：物理主机在前、虚拟机在后，各自按 ID 升序，保证布局确定性
func sortTopologyAssets(list []models.Asset) {
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].IsVirtualMachine != list[j].IsVirtualMachine {
			return !list[i].IsVirtualMachine
		}
		return list[i].ID < list[j].ID
	})
}

func ptrBool(v bool) *bool { return &v }

// buildTopologyGraph 推断入口（纯函数，不触库、不依赖 gin）
func buildTopologyGraph(src topologySource) topologyGraphVO {
	g := topologyGraphVO{
		Nodes:       []topologyNode{},
		Edges:       []topologyEdge{},
		Clusters:    []topologyCluster{},
		Diagnostics: []topologyDiagnostic{},
	}
	diag := func(code, entity, format string, args ...interface{}) {
		g.Diagnostics = append(g.Diagnostics, topologyDiagnostic{Code: code, Entity: entity, Detail: fmt.Sprintf(format, args...)})
	}
	seenEdge := map[string]bool{}
	addEdge := func(source, target, class string, confidence float64, origin, label string) {
		if source == "" || target == "" || source == target {
			return
		}
		id := "e:" + source + ">" + target
		if seenEdge[id] {
			return
		}
		seenEdge[id] = true
		g.Edges = append(g.Edges, topologyEdge{ID: id, Source: source, Target: target, Class: class, Confidence: confidence, Origin: origin, Label: label})
	}

	// ── 索引 ─────────────────────────────────────────────────
	regions := append([]models.Region{}, src.Regions...)
	sort.SliceStable(regions, func(i, j int) bool {
		if regions[i].SortOrder != regions[j].SortOrder {
			return regions[i].SortOrder < regions[j].SortOrder
		}
		return regions[i].ID < regions[j].ID
	})
	regionByID := make(map[uint]*models.Region, len(regions))
	for i := range regions {
		regionByID[regions[i].ID] = &regions[i]
	}

	assets := append([]models.Asset{}, src.Assets...)
	sort.SliceStable(assets, func(i, j int) bool { return assets[i].ID < assets[j].ID })
	assetByID := make(map[uint]*models.Asset, len(assets))
	for i := range assets {
		assetByID[assets[i].ID] = &assets[i]
	}

	fws := append([]models.FirewallNode{}, src.FirewallNodes...)
	sort.SliceStable(fws, func(i, j int) bool {
		if fws[i].SortOrder != fws[j].SortOrder {
			return fws[i].SortOrder < fws[j].SortOrder
		}
		return fws[i].ID < fws[j].ID
	})
	fwByNode := make(map[uint]*models.FirewallNode, len(fws))
	fwByAsset := make(map[uint]*models.FirewallNode, len(fws))
	for i := range fws {
		fwByNode[fws[i].ID] = &fws[i]
		fwByAsset[fws[i].AssetID] = &fws[i]
	}

	fwNodeByRegion := make(map[uint]uint, len(src.RegionLinks))
	for _, l := range src.RegionLinks {
		if _, dup := fwNodeByRegion[l.RegionID]; !dup {
			fwNodeByRegion[l.RegionID] = l.FirewallNodeID
		}
	}

	assetsByRegion := make(map[uint][]models.Asset)
	for _, a := range assets {
		assetsByRegion[a.RegionID] = append(assetsByRegion[a.RegionID], a)
	}
	for id := range assetsByRegion {
		sortTopologyAssets(assetsByRegion[id])
	}

	// ── 防火墙主干 ────────────────────────────────────────────
	g.Nodes = append(g.Nodes, topologyNode{ID: "internet", Kind: topologyKindInternet, Label: "互联网", Sublabel: "虚拟根节点"})

	effParent, cycleBroken, parentMissing := firewallEffectiveParents(fws, fwByNode)
	for _, id := range cycleBroken {
		diag("CYCLE_BROKEN", "fw:"+fmt.Sprint(id), "上级链路成环，已在该节点断链并按边界防火墙处理")
	}
	for _, id := range parentMissing {
		diag("PARENT_MISSING", "fw:"+fmt.Sprint(id), "上级防火墙节点已不存在，按边界防火墙处理")
	}

	fwIP := make(map[uint]string, len(fws))
	for _, n := range fws {
		nodeID := "fw:" + fmt.Sprint(n.ID)
		asset := assetByID[n.AssetID]
		out := topologyNode{ID: nodeID, Kind: topologyKindFirewall}
		if asset == nil {
			out.Label = "(设备已删除) #" + fmt.Sprint(n.ID)
			out.Invalid = true
			diag("FIREWALL_ASSET_MISSING", nodeID, "防火墙节点对应的资产已从台账删除")
		} else {
			out.Label = asset.ComputerName
			out.IP = strings.TrimSpace(asset.IPAddress)
			out.Sublabel = out.IP
			out.RegionID = asset.RegionID
			fwIP[n.ID] = out.IP
			if out.IP != "" {
				if ip, ok, _ := parseHostIP(out.IP); ok {
					out.IP = ip.String()
					fwIP[n.ID] = out.IP
				} else {
					out.IPValid = ptrBool(false)
					diag("BAD_IP", nodeID, "防火墙 IP %s 无法解析，未参与网段归属判定", out.IP)
				}
			}
		}
		g.Nodes = append(g.Nodes, out)
	}
	for _, n := range fws {
		self := "fw:" + fmt.Sprint(n.ID)
		parent := effParent[n.ID]
		if parent == 0 {
			addEdge("internet", self, topologyEdgeBackbone, 1.0, "explicit", "")
			continue
		}
		addEdge("fw:"+fmt.Sprint(parent), self, topologyEdgeBackbone, 1.0, "explicit", "")
	}

	// ── 区域容器 + 推断接入交换机 ──────────────────────────────
	type clusterDraft struct {
		cluster  topologyCluster
		switchID string
		regionID uint
	}
	drafts := []clusterDraft{}
	draftByRegion := map[uint]int{}
	// modeledFW 标记防火墙池区域内已建节点的资产，它们进主干而不是容器
	modeledFW := func(assetID uint) bool { _, ok := fwByAsset[assetID]; return ok }

	for _, r := range regions {
		if isFirewallPool(r.Name) {
			continue // 防火墙设备池不生成容器，其已建模资产即主干节点
		}
		clusterID := "region:" + fmt.Sprint(r.ID)
		switchID := "sw:" + fmt.Sprint(r.ID)
		c := topologyCluster{ID: clusterID, Name: r.Name, NetworkLevel: r.NetworkLevel}

		subnet := strings.TrimSpace(r.Subnet)
		if subnet == "" {
			c.Subnet = ""
			diag("NO_SUBNET", clusterID, "区域未设置子网，容器不显示 CIDR，网关推断关闭")
		} else if normalized, err := normalizeSubnet(subnet); err != nil {
			diag("BAD_SUBNET", clusterID, "区域子网 %s 不是合法 CIDR，已忽略网段推断", subnet)
			c.Subnet = ""
		} else {
			c.Subnet = normalized
		}

		fwID := fwNodeByRegion[r.ID]
		if fwID == 0 || fwByNode[fwID] == nil {
			c.Unassigned = true
			diag("REGION_NO_FIREWALL", clusterID, "区域未挂靠防火墙，容器独立成框")
		}
		ownNode := "fw:" + fmt.Sprint(fwID)
		if !c.Unassigned {
			c.OwnFirewallID = ownNode
		}
		confidence := 0.75
		if c.Subnet != "" {
			if inside, ok := ipInCIDR(fwIP[fwID], c.Subnet); ok {
				confidence = 0.9
				if inside {
					c.Gateway = fwIP[fwID]
				}
			}
		}
		if !c.Unassigned {
			addEdge(ownNode, switchID, topologyEdgeDownlink, confidence, "inferred", "")
		}

		g.Nodes = append(g.Nodes, topologyNode{
			ID: switchID, Kind: topologyKindSwitch, Label: r.Name + " 接入交换",
			Sublabel: c.Subnet, Parent: clusterID, Inferred: true, RegionID: r.ID,
		})
		draftByRegion[r.ID] = len(drafts)
		drafts = append(drafts, clusterDraft{cluster: c, switchID: switchID, regionID: r.ID})
	}

	// ── 资产入容器 ────────────────────────────────────────────
	// 有宿主机可用的虚拟机只保留「宿主机 → 虚拟机」这一条边：再挂一条交换机接入边会让
	// 交换机凭空多出十几条线，既不符合真实接线方式，也会把区域内呈放射状糊成一团。
	vmHasHost := map[string]bool{}
	for _, a := range assets {
		if !a.IsVirtualMachine || a.HostAssetID == nil {
			continue
		}
		if assetByID[*a.HostAssetID] != nil {
			vmHasHost["asset:"+fmt.Sprint(a.ID)] = true
		}
	}
	placeAsset := func(a models.Asset, clusterID, switchID, subnet string) {
		nodeID := "asset:" + fmt.Sprint(a.ID)
		rawIP := strings.TrimSpace(a.IPAddress)
		kind := topologyKindHost
		if a.IsVirtualMachine {
			kind = topologyKindVM
		}
		ip, ipOK, ipv4 := parseHostIP(rawIP)
		out := topologyNode{
			ID: nodeID, Kind: kind, Label: a.ComputerName, Parent: clusterID,
			Sublabel: rawIP, IP: rawIP, OSName: a.OSType.Name, RegionID: a.RegionID,
		}
		if rawIP != "" {
			out.IPValid = ptrBool(ipOK)
			if !ipOK {
				// 标签保留原文：绝不静默丢弃用户录入的数据
				diag("BAD_IP", nodeID, "IP %s 无法解析，未参与任何网段推断", rawIP)
			} else if !ipv4 {
				diag("NOT_IPV4", nodeID, "IP %s 为 IPv6，不参与 CIDR 匹配", rawIP)
				out.IP = ip.String()
			} else {
				out.IP = ip.String()
			}
		}
		confidence := 0.85
		if ipOK && ipv4 && subnet != "" {
			if inside, ok := ipInCIDR(out.IP, subnet); ok && !inside {
				// region_id 是显式事实，优先于网段推算：资产仍留在声明的容器内
				confidence = 0.5
				diag("OUT_OF_SUBNET", nodeID, "IP %s 不在区域网段 %s 内，按 region_id 归属保留在容器内", out.IP, subnet)
			}
		}
		g.Nodes = append(g.Nodes, out)
		if vmHasHost[nodeID] {
			return
		}
		addEdge(switchID, nodeID, topologyEdgeAccess, confidence, "inferred", "")
	}

	orphan := []models.Asset{}
	for _, r := range regions {
		if idx, ok := draftByRegion[r.ID]; ok {
			subnet := drafts[idx].cluster.Subnet
			for _, a := range assetsByRegion[r.ID] {
				if modeledFW(a.ID) {
					continue
				}
				placeAsset(a, drafts[idx].cluster.ID, drafts[idx].switchID, subnet)
				drafts[idx].cluster.AssetCount++
			}
			continue
		}
		// 防火墙池区域，或区域已不存在
		for _, a := range assetsByRegion[r.ID] {
			if modeledFW(a.ID) {
				continue
			}
			orphan = append(orphan, a)
			if isFirewallPool(r.Name) {
				diag("FIREWALL_POOL_ASSET", "asset:"+fmt.Sprint(a.ID), "%s 位于防火墙设备池但未建防火墙节点，归入未分区", a.ComputerName)
			} else {
				diag("REGION_DELETED", "asset:"+fmt.Sprint(a.ID), "所属区域 #%d 已不存在", a.RegionID)
			}
		}
	}
	for _, a := range assetsByRegion[0] {
		if !modeledFW(a.ID) {
			orphan = append(orphan, a)
		}
	}
	unknown := []models.Asset{}
	for _, a := range assets {
		if _, ok := regionByID[a.RegionID]; ok || a.RegionID == 0 {
			continue
		}
		unknown = append(unknown, a)
		if modeledFW(a.ID) {
			continue
		}
		diag("REGION_DELETED", "asset:"+fmt.Sprint(a.ID), "%s 所属区域 #%d 已不存在", a.ComputerName, a.RegionID)
	}
	orphan = append(orphan, unknown...)
	sortTopologyAssets(orphan)

	if len(orphan) > 0 {
		g.Nodes = append(g.Nodes, topologyNode{
			ID: "sw:orphan", Kind: topologyKindSwitch, Label: "未分区 接入交换",
			Parent: topologyOrphanClusterID, Inferred: true,
		})
		drafts = append(drafts, clusterDraft{
			cluster:  topologyCluster{ID: topologyOrphanClusterID, Name: "未分区资产", Unassigned: true, AssetCount: len(orphan)},
			switchID: "sw:orphan",
		})
		diag("ORPHAN_ASSETS", topologyOrphanClusterID, "%d 台资产无法归属到任何已挂靠区域", len(orphan))
		for _, a := range orphan {
			placeAsset(a, topologyOrphanClusterID, "sw:orphan", "")
		}
	}

	// ── 虚拟机挂到宿主机 ───────────────────────────────────────
	for _, a := range assets {
		if !a.IsVirtualMachine {
			continue
		}
		vmID := "asset:" + fmt.Sprint(a.ID)
		if a.HostAssetID == nil {
			diag("VM_HOST_MISSING", vmID, "未登记宿主机，仅挂区域接入交换")
			continue
		}
		host := assetByID[*a.HostAssetID]
		if host == nil {
			diag("VM_HOST_MISSING", vmID, "宿主机资产 #%d 不存在，仅挂区域接入交换", *a.HostAssetID)
			continue
		}
		if host.IsVirtualMachine {
			diag("VM_HOST_IS_VM", vmID, "宿主机 %s 自身被标记为虚拟机", host.ComputerName)
		}
		addEdge("asset:"+fmt.Sprint(host.ID), vmID, topologyEdgeVirtual, 1.0, "explicit", "")
		if host.RegionID != a.RegionID {
			diag("VM_HOST_REGION_MISMATCH", vmID, "宿主机 %s 位于另一区域，形成跨容器链路", host.ComputerName)
		}
	}

	// ── WAN 边：只做精确 IP 匹配，无命中即不渲染 ────────────────
	// 现网数据中专线全为厂区段、IPsec 对端为文档地址，命中数恒为 0；
	// 这里保留机制并把缺口作为数据债上报，而不是画出悬空的假节点。
	resolveByIP := func(raw string) (string, bool) {
		ip, ok, _ := parseHostIP(raw)
		if !ok {
			return "", false
		}
		want := ip.String()
		for i := range assets { // assets 已按 ID 升序，重复 IP 时结果确定
			if got, gok, _ := parseHostIP(assets[i].IPAddress); gok && got.String() == want {
				return "asset:" + fmt.Sprint(assets[i].ID), true
			}
		}
		return "", false
	}
	unlinkedWAN := 0
	for _, v := range src.IPsecVPNs {
		a, okA := resolveByIP(v.LocalIP)
		b, okB := resolveByIP(v.RemoteIP)
		if !okA || !okB || a == b {
			unlinkedWAN++
			continue
		}
		addEdge(a, b, topologyEdgeWAN, 0.7, "explicit", v.TunnelName)
	}
	for _, l := range src.DedicatedLines {
		id, ok := resolveByIP(l.Gateway)
		if !ok {
			unlinkedWAN++
			continue
		}
		addEdge("internet", id, topologyEdgeWAN, 0.5, "inferred",
			fmt.Sprintf("%s %d/%dM", l.Carrier, l.BandwidthUp, l.BandwidthDown))
	}

	// ── 重复 IP（绝不据 IP 相等推断链路，仅上报）─────────────────
	byIP := map[string][]string{}
	for _, a := range assets {
		if ip, ok, _ := parseHostIP(a.IPAddress); ok {
			key := ip.String()
			byIP[key] = append(byIP[key], "asset:"+fmt.Sprint(a.ID))
		}
	}
	for _, key := range sortedKeys(byIP) {
		if len(byIP[key]) < 2 {
			continue
		}
		for _, entity := range byIP[key] {
			diag("DUPLICATE_IP", entity, "IP %s 与 %d 台设备重复，未据此推断任何链路", key, len(byIP[key])-1)
		}
	}

	// ── 汇总 ─────────────────────────────────────────────────
	for _, d := range drafts {
		c := d.cluster
		if c.NetworkLevel == 0 && c.ID != topologyOrphanClusterID {
			c.Anomalies = append(c.Anomalies, "NETWORK_LEVEL_UNSET")
		}
		g.Clusters = append(g.Clusters, c)
	}
	inferredEdges := 0
	for _, e := range g.Edges {
		if e.Origin == "inferred" {
			inferredEdges++
		}
	}
	g.Stats = topologyStats{
		NodeCount: len(g.Nodes), EdgeCount: len(g.Edges), ClusterCount: len(g.Clusters),
		InferredEdgeCount: inferredEdges, DiagnosticCount: len(g.Diagnostics), WanUnlinked: unlinkedWAN,
	}
	return g
}

func sortedKeys(m map[string][]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// GetTopologyGraph 拓扑图生成Ⅱ数据源
func GetTopologyGraph(c *gin.Context) {
	db := database.GetDB()
	var src topologySource
	if err := db.Find(&src.Regions).Error; err != nil {
		c.JSON(http.StatusOK, gin.H{"code": 500, "message": "查询区域失败"})
		return
	}
	if err := db.Find(&src.FirewallNodes).Error; err != nil {
		c.JSON(http.StatusOK, gin.H{"code": 500, "message": "查询防火墙节点失败"})
		return
	}
	if err := db.Find(&src.RegionLinks).Error; err != nil {
		c.JSON(http.StatusOK, gin.H{"code": 500, "message": "查询区域挂靠失败"})
		return
	}
	if err := db.Preload("OSType").Find(&src.Assets).Error; err != nil {
		c.JSON(http.StatusOK, gin.H{"code": 500, "message": "查询资产失败"})
		return
	}
	// WAN 关联是可选增强，读失败不影响主图
	db.Find(&src.IPsecVPNs)
	db.Find(&src.DedicatedLines)

	c.JSON(http.StatusOK, gin.H{"code": 200, "data": buildTopologyGraph(src)})
}
