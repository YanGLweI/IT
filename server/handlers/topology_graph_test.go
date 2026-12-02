package handlers

import (
	"encoding/json"
	"os"
	"testing"

	"it-platform-server/config"
	"it-platform-server/models"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func tpAsset(id, regionID uint, name, ip, os string, vm bool, host *uint) models.Asset {
	a := models.Asset{ID: id, RegionID: regionID, ComputerName: name, IPAddress: ip, IsVirtualMachine: vm}
	a.OSType = models.OSType{Name: os}
	if host != nil {
		h := *host
		a.HostAssetID = &h
	}
	return a
}

func tpRegion(id uint, name, subnet string, level, sort int) models.Region {
	return models.Region{ID: id, Name: name, Subnet: subnet, NetworkLevel: level, SortOrder: sort}
}

func edgeCount(g topologyGraphVO, class string) int {
	n := 0
	for _, e := range g.Edges {
		if e.Class == class {
			n++
		}
	}
	return n
}

func findEdge(g topologyGraphVO, source, target string) (topologyEdge, bool) {
	for _, e := range g.Edges {
		if e.Source == source && e.Target == target {
			return e, true
		}
	}
	return topologyEdge{}, false
}

func findNode(g topologyGraphVO, id string) (topologyNode, bool) {
	for _, n := range g.Nodes {
		if n.ID == id {
			return n, true
		}
	}
	return topologyNode{}, false
}

func findCluster(g topologyGraphVO, id string) (topologyCluster, bool) {
	for _, c := range g.Clusters {
		if c.ID == id {
			return c, true
		}
	}
	return topologyCluster{}, false
}

func diagCount(g topologyGraphVO, code string) int {
	n := 0
	for _, d := range g.Diagnostics {
		if d.Code == code {
			n++
		}
	}
	return n
}

func hasDiag(g topologyGraphVO, code, entity string) bool {
	for _, d := range g.Diagnostics {
		if d.Code == code && d.Entity == entity {
			return true
		}
	}
	return false
}

// 贴近生产数据的最小骨架：防火墙池区域 + 防火墙树 + 一个挂靠区域 + 主机/虚拟机
func TestTopologyGraphSpineAndZone(t *testing.T) {
	src := topologySource{
		Regions: []models.Region{
			tpRegion(19, "Firewall", "", 0, 0),
			tpRegion(18, "SM Server", "10.67.254.0/24", 5, 1),
		},
		FirewallNodes: []models.FirewallNode{
			{ID: 5, AssetID: 39, ParentID: 0, SortOrder: 0},
			{ID: 12, AssetID: 42, ParentID: 5, SortOrder: 1},
		},
		RegionLinks: []models.RegionFirewall{{RegionID: 18, FirewallNodeID: 12}},
		Assets: []models.Asset{
			tpAsset(39, 19, "FW-IT", "10.66.254.254", "Huawei USG", false, nil),
			tpAsset(42, 19, "FW-SM", "10.67.254.254", "Huawei USG", false, nil),
			tpAsset(100, 18, "SRV-01", "10.67.254.10", "RHEL 9", false, nil),
			tpAsset(101, 18, "VM-01", "10.67.254.11", "Windows Server 2022", true, u(100)),
		},
	}
	g := buildTopologyGraph(src)

	if edgeCount(g, topologyEdgeBackbone) != 2 {
		t.Errorf("backbone edges = %d, want 2", edgeCount(g, topologyEdgeBackbone))
	}
	if _, ok := findEdge(g, "internet", "fw:5"); !ok {
		t.Error("缺少 互联网 → 边界防火墙 边")
	}
	if _, ok := findEdge(g, "fw:5", "fw:12"); !ok {
		t.Error("缺少 父防火墙 → 子防火墙 边")
	}
	if _, ok := findEdge(g, "fw:12", "sw:18"); !ok {
		t.Error("缺少 防火墙 → 区域接入交换 边")
	}
	if _, ok := findEdge(g, "sw:18", "asset:100"); !ok {
		t.Error("缺少 接入交换 → 主机 边")
	}
	if _, ok := findEdge(g, "asset:100", "asset:101"); !ok {
		t.Error("缺少 宿主机 → 虚拟机 边")
	}
	// 有宿主机的虚拟机不得再挂一条交换机接入边，否则交换机凭空多出放射状线
	if _, ok := findEdge(g, "sw:18", "asset:101"); ok {
		t.Error("已有宿主机的虚拟机不应同时挂接入交换边")
	}
	if edgeCount(g, topologyEdgeAccess) != 1 {
		t.Errorf("access edges = %d, want 1（只统计物理主机）", edgeCount(g, topologyEdgeAccess))
	}

	// 防火墙池区域不得生成容器
	if _, ok := findCluster(g, "region:19"); ok {
		t.Error("Firewall 池区域不应生成容器")
	}
	if len(g.Clusters) != 1 {
		t.Errorf("cluster count = %d, want 1", len(g.Clusters))
	}
	c, _ := findCluster(g, "region:18")
	if c.Gateway != "10.67.254.254" {
		t.Errorf("gateway = %q, want 10.67.254.254（FW IP 命中本段）", c.Gateway)
	}
	if c.OwnFirewallID != "fw:12" || c.Unassigned {
		t.Errorf("区域挂靠信息错误: own=%q unassigned=%v", c.OwnFirewallID, c.Unassigned)
	}
	if c.AssetCount != 2 {
		t.Errorf("assetCount = %d, want 2", c.AssetCount)
	}
	if c.NetworkLevel != 5 {
		t.Errorf("networkLevel = %d, want 5", c.NetworkLevel)
	}

	// 池区域内已建模资产进主干，不落容器、不算孤儿
	if n, ok := findNode(g, "asset:39"); ok && n.Parent != "" {
		t.Errorf("防火墙资产不应挂容器，实际 parent=%q", n.Parent)
	}
	if _, ok := findCluster(g, topologyOrphanClusterID); ok {
		t.Error("不应产生未分区容器")
	}
	sw, ok := findNode(g, "sw:18")
	if !ok || !sw.Inferred || sw.Kind != topologyKindSwitch {
		t.Error("区域接入交换必须是标记为 inferred 的 switch 节点")
	}
	if g.Stats.WanUnlinked != 0 {
		t.Errorf("wanUnlinked = %d, want 0", g.Stats.WanUnlinked)
	}
}

func TestTopologyGraphDirtyIPs(t *testing.T) {
	tests := []struct {
		name      string
		ip        string
		wantDiag  string
		wantValid bool
	}{
		{name: "八位组越界", ip: "10.10.10.666", wantDiag: "BAD_IP", wantValid: false},
		{name: "尾点", ip: "10.10.1.10.", wantDiag: "BAD_IP", wantValid: false},
		{name: "空串", ip: "", wantDiag: "", wantValid: false},
		{name: "IPv6", ip: "fe80::1", wantDiag: "NOT_IPV4", wantValid: true},
		{name: "不在本段", ip: "10.99.9.9", wantDiag: "OUT_OF_SUBNET", wantValid: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			src := topologySource{
				Regions:       []models.Region{tpRegion(1, "Seg", "10.1.1.0/24", 3, 0)},
				RegionLinks:   []models.RegionFirewall{{RegionID: 1, FirewallNodeID: 7}},
				FirewallNodes: []models.FirewallNode{{ID: 7, AssetID: 70, ParentID: 0}},
				Assets: []models.Asset{
					tpAsset(70, 1, "FW", "10.1.1.254", "USG", false, nil),
					tpAsset(1, 1, "HOST-A", tt.ip, "RHEL 9", false, nil),
				},
			}
			g := buildTopologyGraph(src)

			// 任何脏 IP 都必须正常出图：节点在、接入边在
			if _, ok := findNode(g, "asset:1"); !ok {
				t.Fatal("资产节点丢失")
			}
			if _, ok := findEdge(g, "sw:1", "asset:1"); !ok {
				t.Fatal("脏 IP 资产的接入边被误删")
			}
			if tt.wantDiag != "" && diagCount(g, tt.wantDiag) == 0 {
				t.Errorf("缺少诊断 %s", tt.wantDiag)
			}
			if tt.wantDiag == "" && diagCount(g, "BAD_IP")+diagCount(g, "NOT_IPV4")+diagCount(g, "OUT_OF_SUBNET") != 0 {
				t.Error("空 IP 不应产生 IP 类诊断")
			}
			if tt.ip != "" {
				n, _ := findNode(g, "asset:1")
				if n.IPValid == nil || *n.IPValid != tt.wantValid {
					t.Errorf("ipValid = %v, want %v", n.IPValid, tt.wantValid)
				}
				// 原始录入必须保留在标签上，绝不静默丢弃
				if n.Sublabel != tt.ip {
					t.Errorf("sublabel = %q, want 原文 %q", n.Sublabel, tt.ip)
				}
			}
			// 越界网段的边降级
			if tt.wantDiag == "OUT_OF_SUBNET" {
				e, _ := findEdge(g, "sw:1", "asset:1")
				if e.Confidence >= 0.85 {
					t.Errorf("越界网段置信度应降级，实际 %v", e.Confidence)
				}
			}
		})
	}
}

func TestTopologyGraphDuplicateIP(t *testing.T) {
	src := topologySource{
		Regions:       []models.Region{tpRegion(1, "Seg", "10.10.10.0/24", 2, 0)},
		RegionLinks:   []models.RegionFirewall{{RegionID: 1, FirewallNodeID: 7}},
		FirewallNodes: []models.FirewallNode{{ID: 7, AssetID: 70, ParentID: 0}},
		Assets: []models.Asset{
			tpAsset(70, 1, "FW", "10.10.10.254", "USG", false, nil),
			tpAsset(1, 1, "test-pc", "10.10.10.10", "Windows 10", false, nil),
			tpAsset(2, 1, "qweqwe", "10.10.10.10", "Windows 11", false, nil),
		},
	}
	g := buildTopologyGraph(src)

	if !hasDiag(g, "DUPLICATE_IP", "asset:1") || !hasDiag(g, "DUPLICATE_IP", "asset:2") {
		t.Error("重复 IP 未逐台上报")
	}
	// 绝不允许据 IP 相等推断出 资产↔资产 链路
	for _, e := range g.Edges {
		if e.Source == "asset:1" && e.Target == "asset:2" {
			t.Fatal("重复 IP 被错误推断成链路")
		}
	}
	if edgeCount(g, topologyEdgeAccess) != 2 {
		t.Errorf("access edges = %d, want 2（两台都只挂交换机）", edgeCount(g, topologyEdgeAccess))
	}
}

func TestTopologyGraphParentCycle(t *testing.T) {
	src := topologySource{
		Regions: []models.Region{tpRegion(1, "Seg", "10.1.1.0/24", 3, 0)},
		FirewallNodes: []models.FirewallNode{
			{ID: 1, AssetID: 10, ParentID: 2},
			{ID: 2, AssetID: 20, ParentID: 1}, // 与 1 互指成环
			{ID: 3, AssetID: 30, ParentID: 3}, // 自环
		},
		Assets: []models.Asset{
			tpAsset(10, 1, "FW-A", "10.1.1.1", "USG", false, nil),
			tpAsset(20, 1, "FW-B", "10.1.1.2", "USG", false, nil),
			tpAsset(30, 1, "FW-C", "10.1.1.3", "USG", false, nil),
		},
	}
	g := buildTopologyGraph(src) // 必须返回而不是无限递归

	if diagCount(g, "CYCLE_BROKEN") != 2 {
		t.Errorf("CYCLE_BROKEN = %d, want 2", diagCount(g, "CYCLE_BROKEN"))
	}
	// 断链后每张图都要能连通到互联网
	for _, id := range []string{"fw:1", "fw:2", "fw:3"} {
		reachable := map[string]bool{"internet": true}
		edges := g.Edges
		for changed := true; changed; {
			changed = false
			for _, e := range edges {
				if reachable[e.Source] && !reachable[e.Target] {
					reachable[e.Target] = true
					changed = true
				}
			}
		}
		if !reachable[id] {
			t.Errorf("%s 断链后无法从互联网到达", id)
		}
	}
	// 环在最大 ID 处断开：fw:2 提升为边界，fw:1 仍挂在其下
	if _, ok := findEdge(g, "internet", "fw:2"); !ok {
		t.Error("断环后 fw:2 应提升为边界防火墙")
	}
	if _, ok := findEdge(g, "fw:2", "fw:1"); !ok {
		t.Error("断环后应保留 fw:2 → fw:1")
	}
}

func TestTopologyGraphParentMissing(t *testing.T) {
	src := topologySource{
		Regions:       []models.Region{tpRegion(1, "Seg", "10.1.1.0/24", 3, 0)},
		FirewallNodes: []models.FirewallNode{{ID: 4, AssetID: 40, ParentID: 999}},
		Assets:        []models.Asset{tpAsset(40, 1, "FW-D", "10.1.1.254", "USG", false, nil)},
	}
	g := buildTopologyGraph(src)
	if !hasDiag(g, "PARENT_MISSING", "fw:4") {
		t.Error("上级缺失未上报")
	}
	if _, ok := findEdge(g, "internet", "fw:4"); !ok {
		t.Error("上级缺失应提升为边界防火墙")
	}
}

func TestTopologyGraphFirewallAssetDeleted(t *testing.T) {
	src := topologySource{
		Regions:       []models.Region{tpRegion(1, "Seg", "10.1.1.0/24", 3, 0)},
		FirewallNodes: []models.FirewallNode{{ID: 5, AssetID: 99, ParentID: 0}},
		RegionLinks:   []models.RegionFirewall{{RegionID: 1, FirewallNodeID: 5}},
	}
	g := buildTopologyGraph(src)
	n, ok := findNode(g, "fw:5")
	if !ok || !n.Invalid {
		t.Fatal("已删除设备的防火墙节点应保留并标记 invalid")
	}
	if _, ok := findEdge(g, "fw:5", "sw:1"); !ok {
		t.Error("无效防火墙仍需保留子树，避免布局跳位")
	}
	if diagCount(g, "FIREWALL_ASSET_MISSING") != 1 {
		t.Error("缺少 FIREWALL_ASSET_MISSING 诊断")
	}
}

func TestTopologyGraphUnassignedRegion(t *testing.T) {
	src := topologySource{
		Regions: []models.Region{tpRegion(2, "Lonely", "10.2.2.0/24", 4, 0)},
		Assets:  []models.Asset{tpAsset(200, 2, "SRV-X", "10.2.2.5", "RHEL 9", false, nil)},
	}
	g := buildTopologyGraph(src)
	c, ok := findCluster(g, "region:2")
	if !ok || !c.Unassigned {
		t.Fatal("未挂靠防火墙的区域应标记 unassigned 并出框")
	}
	if !hasDiag(g, "REGION_NO_FIREWALL", "region:2") {
		t.Error("缺少 REGION_NO_FIREWALL 诊断")
	}
	if _, ok := findEdge(g, "sw:2", "asset:200"); !ok {
		t.Error("区域内部接入边不应因未挂靠而丢失")
	}
	if edgeCount(g, topologyEdgeDownlink) != 0 {
		t.Error("未挂靠区域不应凭空产生下挂边")
	}
}

func TestTopologyGraphVirtualMachineFallbacks(t *testing.T) {
	src := topologySource{
		Regions: []models.Region{
			tpRegion(1, "A", "10.1.1.0/24", 3, 0),
			tpRegion(2, "B", "10.2.2.0/24", 3, 1),
		},
		Assets: []models.Asset{
			tpAsset(10, 1, "HOST-A", "10.1.1.10", "VMware ESXi 8", false, nil),
			tpAsset(11, 2, "VM-ORPHAN", "10.2.2.11", "Windows", true, nil),
			tpAsset(12, 2, "VM-MISSING", "10.2.2.12", "Windows", true, u(9999)),
			tpAsset(13, 2, "VM-CROSS", "10.2.2.13", "Windows", true, u(10)),
		},
	}
	g := buildTopologyGraph(src)

	if !hasDiag(g, "VM_HOST_MISSING", "asset:11") {
		t.Error("未登记宿主机未上报")
	}
	if !hasDiag(g, "VM_HOST_MISSING", "asset:12") {
		t.Error("宿主机不存在未上报")
	}
	if !hasDiag(g, "VM_HOST_REGION_MISMATCH", "asset:13") {
		t.Error("跨区宿主机未上报")
	}
	// 三台 VM 都必须落进自己的容器，绝不因宿主异常而被丢弃
	for _, tc := range []struct{ id, parent string }{{"asset:11", "region:2"}, {"asset:12", "region:2"}, {"asset:13", "region:2"}} {
		n, ok := findNode(g, tc.id)
		if !ok || n.Parent != tc.parent {
			t.Errorf("%s 应留在 %s，实际 ok=%v parent=%q", tc.id, tc.parent, ok, n.Parent)
		}
	}
	// 宿主机异常的两台退化为挂交换机，跨区的那台走跨容器虚线边
	if _, ok := findEdge(g, "sw:2", "asset:11"); !ok {
		t.Error("无宿主的 VM 应挂本区交换机")
	}
	if _, ok := findEdge(g, "asset:10", "asset:13"); !ok {
		t.Error("跨区 VM 应保留到宿主机的 virtual 边")
	}
	if c, _ := findCluster(g, "region:2"); c.AssetCount != 3 {
		t.Errorf("region 2 assetCount = %d, want 3", c.AssetCount)
	}
}

func TestTopologyGraphOrphanAssets(t *testing.T) {
	src := topologySource{
		Regions: []models.Region{tpRegion(1, "Firewall", "", 0, 0), tpRegion(2, "Live", "10.2.2.0/24", 3, 1)},
		FirewallNodes: []models.FirewallNode{
			{ID: 5, AssetID: 50, ParentID: 0},
		},
		Assets: []models.Asset{
			tpAsset(50, 1, "FW-IT", "10.2.2.254", "USG", false, nil),
			tpAsset(51, 1, "UNMODELED-FW", "10.2.2.1", "USG", false, nil),  // 在池区域但没建节点
			tpAsset(52, 77, "GONE-REGION", "10.7.7.7", "RHEL", false, nil), // 区域已删
		},
	}
	g := buildTopologyGraph(src)
	c, ok := findCluster(g, topologyOrphanClusterID)
	if !ok {
		t.Fatal("应生成未分区容器")
	}
	if c.AssetCount != 2 {
		t.Errorf("未分区数量 = %d, want 2", c.AssetCount)
	}
	if diagCount(g, "FIREWALL_POOL_ASSET") != 1 {
		t.Error("池区域未建模设备未上报")
	}
	if diagCount(g, "REGION_DELETED") != 1 {
		t.Error("区域已删除的资产未上报")
	}
}

func TestTopologyGraphBadSubnet(t *testing.T) {
	src := topologySource{
		Regions:       []models.Region{tpRegion(1, "Broken", "not-a-cidr", 3, 0), tpRegion(2, "Empty", "", 0, 1)},
		RegionLinks:   []models.RegionFirewall{{RegionID: 1, FirewallNodeID: 7}, {RegionID: 2, FirewallNodeID: 7}},
		FirewallNodes: []models.FirewallNode{{ID: 7, AssetID: 70, ParentID: 0}},
		Assets: []models.Asset{
			tpAsset(70, 1, "FW", "10.1.1.254", "USG", false, nil),
			tpAsset(1, 1, "SRV", "10.1.1.5", "RHEL 9", false, nil),
			tpAsset(2, 2, "SRV2", "10.2.2.5", "RHEL 9", false, nil),
		},
	}
	g := buildTopologyGraph(src)
	if !hasDiag(g, "BAD_SUBNET", "region:1") {
		t.Error("非法 CIDR 未上报")
	}
	if !hasDiag(g, "NO_SUBNET", "region:2") {
		t.Error("空子网未上报")
	}
	if c, _ := findCluster(g, "region:1"); c.Subnet != "" {
		t.Error("非法 CIDR 必须清空，避免前端显示坏值")
	}
	// 网段推断关闭后仍应凭 region_firewalls 出下挂边（置信度降级）
	e, ok := findEdge(g, "fw:7", "sw:1")
	if !ok {
		t.Fatal("非法子网不应丢掉挂靠关系")
	}
	if e.Confidence >= 0.9 {
		t.Errorf("无网段佐证时置信度应降级，实际 %v", e.Confidence)
	}
	// 未定级区域要能被前端识别成中性灰
	if c, _ := findCluster(g, "region:2"); c.NetworkLevel != 0 {
		t.Error("network_level=0 必须原样传出，不得回落到等级配色")
	}
}

func TestTopologyGraphWANNotFabricated(t *testing.T) {
	src := topologySource{
		Regions:       []models.Region{tpRegion(1, "Seg", "10.1.1.0/24", 3, 0)},
		RegionLinks:   []models.RegionFirewall{{RegionID: 1, FirewallNodeID: 7}},
		FirewallNodes: []models.FirewallNode{{ID: 7, AssetID: 70, ParentID: 0}},
		Assets: []models.Asset{
			tpAsset(70, 1, "FW", "10.1.1.254", "USG", false, nil),
			tpAsset(1, 1, "SRV", "10.1.1.5", "RHEL 9", false, nil),
		},
		// 生产实况：专线是厂区段、IPsec 对端是文档地址
		IPsecVPNs:      []models.IPsecVpn{{TunnelName: "TEST", LocalIP: "10.0.0.1", RemoteIP: "203.0.113.5"}},
		DedicatedLines: []models.DedicatedLine{{Factory: "A厂区", Carrier: "电信", Gateway: "192.168.1.1", BandwidthUp: 100, BandwidthDown: 200}},
	}
	g := buildTopologyGraph(src)
	if edgeCount(g, topologyEdgeWAN) != 0 {
		t.Error("关联不到台账时不得凭空画 WAN 边")
	}
	if g.Stats.WanUnlinked != 2 {
		t.Errorf("wanUnlinked = %d, want 2（数据债要显式暴露）", g.Stats.WanUnlinked)
	}
}

func TestTopologyGraphWANResolved(t *testing.T) {
	src := topologySource{
		Regions:       []models.Region{tpRegion(1, "Seg", "10.1.1.0/24", 3, 0), tpRegion(2, "Peer", "10.2.2.0/24", 3, 1)},
		RegionLinks:   []models.RegionFirewall{{RegionID: 1, FirewallNodeID: 7}, {RegionID: 2, FirewallNodeID: 7}},
		FirewallNodes: []models.FirewallNode{{ID: 7, AssetID: 70, ParentID: 0}},
		Assets: []models.Asset{
			tpAsset(70, 1, "FW", "10.1.1.254", "USG", false, nil),
			tpAsset(1, 1, "VPN-A", "10.1.1.5", "StrongSwan", false, nil),
			tpAsset(2, 2, "VPN-B", "10.2.2.5", "StrongSwan", false, nil),
		},
		IPsecVPNs: []models.IPsecVpn{{TunnelName: "总部-分支", LocalIP: " 10.1.1.5 ", RemoteIP: "10.2.2.5"}},
	}
	g := buildTopologyGraph(src)
	e, ok := findEdge(g, "asset:1", "asset:2")
	if !ok || e.Class != topologyEdgeWAN || e.Label != "总部-分支" {
		t.Fatal("两端都能精确匹配时应生成带隧道名的 WAN 边")
	}
	if g.Stats.WanUnlinked != 0 {
		t.Errorf("wanUnlinked = %d, want 0", g.Stats.WanUnlinked)
	}
}

func TestTopologyGraphEmptySource(t *testing.T) {
	g := buildTopologyGraph(topologySource{})
	if len(g.Nodes) != 1 || g.Nodes[0].ID != "internet" {
		t.Errorf("空台账应只输出根节点，实际 %+v", g.Nodes)
	}
	if len(g.Edges) != 0 || len(g.Clusters) != 0 {
		t.Error("空台账不应有边或容器")
	}
	if g.Nodes == nil || g.Edges == nil || g.Clusters == nil || g.Diagnostics == nil {
		t.Error("切片必须初始化为空数组，避免前端拿到 null")
	}
}

// 同一份输入必须得到字节一致的输出，否则回归对比失去意义
func TestTopologyGraphDeterministic(t *testing.T) {
	src := topologySource{
		Regions: []models.Region{
			tpRegion(19, "Firewall", "", 0, 0),
			tpRegion(18, "SM Server", "10.67.254.0/24", 5, 1),
			tpRegion(12, "Production Servers", "10.68.254.0/24", 5, 2),
		},
		FirewallNodes: []models.FirewallNode{
			{ID: 5, AssetID: 39, ParentID: 0},
			{ID: 12, AssetID: 42, ParentID: 5},
		},
		RegionLinks: []models.RegionFirewall{{RegionID: 18, FirewallNodeID: 12}, {RegionID: 12, FirewallNodeID: 5}},
		Assets: []models.Asset{
			tpAsset(39, 19, "FW-IT", "10.66.254.254", "USG", false, nil),
			tpAsset(42, 19, "FW-SM", "10.67.254.254", "USG", false, nil),
			tpAsset(100, 18, "SRV-01", "10.67.254.10", "RHEL 9", false, nil),
			tpAsset(101, 18, "VM-01", "10.67.254.11", "Windows", true, u(100)),
			tpAsset(102, 12, "SRV-02", "10.68.254.10", "Windows Server 2019", false, nil),
			tpAsset(103, 12, "SRV-03", "10.10.10.666", "RHEL 8", false, nil),
		},
	}
	first, err := json.Marshal(buildTopologyGraph(src))
	if err != nil {
		t.Fatal(err)
	}
	// 打乱输入顺序也必须得到同样的输出
	shuffled := src
	shuffled.Regions = []models.Region{src.Regions[2], src.Regions[0], src.Regions[1]}
	shuffled.Assets = []models.Asset{src.Assets[4], src.Assets[0], src.Assets[5], src.Assets[1], src.Assets[3], src.Assets[2]}
	shuffled.RegionLinks = []models.RegionFirewall{{RegionID: 12, FirewallNodeID: 5}, {RegionID: 18, FirewallNodeID: 12}}
	second, err := json.Marshal(buildTopologyGraph(shuffled))
	if err != nil {
		t.Fatal(err)
	}
	if string(first) != string(second) {
		t.Error("输入顺序改变了输出，布局将无法做回归比对")
	}
}

func u(v uint) *uint { return &v }

// TestTopologyGraphLiveDB 对已配置库做只读冒烟：验证 GORM 查询层与推断结果的量级。
// 刻意不调用 database.InitDB()，避免触发 AutoMigrate 改动共享库结构。
// 仅在显式设 IT_TOPOLOGY_LIVE=1 时运行：go test ./handlers/ -run TopologyGraphLiveDB
func TestTopologyGraphLiveDB(t *testing.T) {
	if os.Getenv("IT_TOPOLOGY_LIVE") == "" {
		t.Skip("IT_TOPOLOGY_LIVE 未设置，跳过只读冒烟")
	}
	if err := os.Chdir(".."); err == nil {
		// config.yml 与 key/config-key.pem 都按进程工作目录解析，而 go test 的工作目录是包目录
		defer os.Chdir("handlers") //nolint:errcheck
	}
	if err := config.LoadConfig(); err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}
	db, err := gorm.Open(mysql.Open(config.GetDSN()), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("连接失败: %v", err)
	}
	var src topologySource
	if err := db.Find(&src.Regions).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Find(&src.FirewallNodes).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Find(&src.RegionLinks).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Preload("OSType").Find(&src.Assets).Error; err != nil {
		t.Fatal(err)
	}
	db.Find(&src.IPsecVPNs)
	db.Find(&src.DedicatedLines)

	g := buildTopologyGraph(src)
	t.Logf("区域=%d 防火墙节点=%d 资产=%d", len(src.Regions), len(src.FirewallNodes), len(src.Assets))
	t.Logf("容器=%d 节点=%d 边=%d 推断边=%d 诊断=%d WAN未关联=%d",
		g.Stats.ClusterCount, g.Stats.NodeCount, g.Stats.EdgeCount,
		g.Stats.InferredEdgeCount, g.Stats.DiagnosticCount, g.Stats.WanUnlinked)
	for _, c := range g.Clusters {
		t.Logf("容器 %-26s cidr=%-18s L%d 资产=%d 上级=%s 网关=%s unassigned=%v",
			c.Name, c.Subnet, c.NetworkLevel, c.AssetCount, c.OwnFirewallID, c.Gateway, c.Unassigned)
	}
	counts := map[string]int{}
	for _, d := range g.Diagnostics {
		counts[d.Code]++
	}
	t.Logf("诊断分布 %v", counts)

	if g.Stats.ClusterCount == 0 {
		t.Error("未推断出任何区域容器")
	}
	// 每台边界防火墙都必须能从互联网到达，否则主干断了
	internetEdges := 0
	for _, e := range g.Edges {
		if e.Source == "internet" && e.Class == topologyEdgeBackbone {
			internetEdges++
		}
	}
	if internetEdges == 0 {
		t.Error("没有任何防火墙挂在互联网之下")
	}
	t.Logf("互联网直连防火墙边 %d 条", internetEdges)
}
