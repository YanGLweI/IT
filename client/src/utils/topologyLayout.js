/**
 * 拓扑图生成Ⅱ 布局算法
 *
 * 确定性：同一份输入必定得到同一张图，力导向（cose）做不到这一点，而回归比对必须依赖它。
 * 结构：防火墙主干自顶向下递归成树，每个防火墙下挂的区域框横向打包；
 *       区域内部先放接入交换机，再把主机按货架式分行，虚拟机紧贴在自己的宿主机下方。
 * 只算坐标，不碰 DOM。
 */

// 关键原则：单元格尺寸由「标签」而不是「图标」决定。主机与虚拟机的 名称+IP 是两行文字，
// 远比 40px 图标宽；若按图标排布，相邻标签必然互相压字（上一版就是这么坏掉的）。
export const LAYOUT = {
  CELL_MIN_W: 148,
  H_GAP: 26,
  HOST_W: 40,
  HOST_ICON_H: 40,
  HOST_LABEL_H: 30,
  HOST_ROW_H: 82,
  VM_W: 32,
  VM_ICON_H: 32,
  VM_LABEL_H: 27,
  VM_LINE_H: 70,
  VM_COL_W: 136,
  VM_GAP_X: 14,
  // 每排 3 台：横向空间充裕而纵向紧张（宿主机堆太高会把下级防火墙整排顶下去，
  // 区域框就变成一根细长的柱子）
  VM_PER_LINE: 3,
  ROW_GAP: 38,
  SWITCH_W: 46,
  SWITCH_H: 50,
  FW_W: 50,
  FW_H: 50,
  CLUSTER_PAD: 30,
  CLUSTER_HEADER: 42,
  CLUSTER_GAP: 56,
  MIN_INNER_W: 260,
  // 放宽到约 10 列：区域框越「扁」，接入交换到后排主机的连线要越过的行数就越少。
  // 33 台的 SM Server 从 6 行降到 4 行，穿越数明显下降（实测）。
  MAX_INNER_W: 1800,
  INTERNET_W: 84,
  INTERNET_H: 72,
  RANK_GAP: 170,
  FW_TO_CLUSTER: 96,
  CLUSTER_TO_FW_GAP: 104,
  FW_MIN_SPAN: 280,
  FW_GAP: 96,
  UNASSIGNED_GAP: 130,
  // 横向预算：防火墙子树与区域框排到一行里超过这个宽度就换行，
  // 用纵向空间换横向长度。不限的话 8 个区域能铺到 ~9900 单位，宽高比 6:1，
  // 中间大片空白，导出时还会因为长边过大而被压低倍率。
  MAX_SPINE_W: 4600,
  CLUSTER_ROW_GAP: 56,
  SPINE_ROW_GAP: 120,
  ROOT_GAP: 150
}

function groupBy (list, keyFn) {
  const out = new Map()
  list.forEach(item => {
    const k = keyFn(item)
    if (!out.has(k)) out.set(k, [])
    out.get(k).push(item)
  })
  return out
}

/**
 * 区域内布局：返回内容盒尺寸与各成员的局部坐标（相对内容区左上角 0,0）
 */
function layoutCluster (cluster, members, virtualEdges, opts) {
  const cfg = Object.assign({}, LAYOUT, opts)
  const byId = new Map(members.map(m => [m.id, m]))
  // 只采纳「宿主机与虚拟机同在本容器」的虚拟化边：跨区宿主机的 VM 独占一格，避免坐标互相依赖
  const hostEdges = virtualEdges.filter(e => byId.has(e.source) && byId.has(e.target))
  const vmsUnderHost = groupBy(hostEdges, e => e.source)
  const nestedVMs = new Set(hostEdges.map(e => e.target))

  // 单元格顺序：主机在前（保持后端给出的顺序），未嵌进宿主机的虚拟机单独占格
  const cells = members
    .filter(m => m.id !== cluster.switchID && !nestedVMs.has(m.id))
    .map(m => {
      const vms = vmsUnderHost.get(m.id) || []
      const lines = Math.ceil(vms.length / cfg.VM_PER_LINE)
      const widestLine = Math.min(cfg.VM_PER_LINE, vms.length)
      const vmWidth = widestLine ? widestLine * (cfg.VM_COL_W + cfg.VM_GAP_X) - cfg.VM_GAP_X : 0
      return {
        node: m,
        vms,
        lines,
        // 宿主机带 VM 时，格子必须和它最宽的一排 VM 等宽，否则两排 VM 的标签会横向打架
        width: Math.max(cfg.CELL_MIN_W, vmWidth),
        height: cfg.HOST_ROW_H + (lines ? lines * cfg.VM_LINE_H : 0)
      }
    })

  if (!cells.length) {
    const w = Math.max(cfg.MIN_INNER_W, cfg.SWITCH_W + 120)
    const contentHeight = cfg.CLUSTER_HEADER + cfg.SWITCH_H + 44
    return {
      width: w + cfg.CLUSTER_PAD * 2,
      height: contentHeight + cfg.CLUSTER_PAD * 2,
      contentWidth: w,
      contentHeight,
      local: { [cluster.switchID]: { x: w / 2, y: cfg.CLUSTER_HEADER + cfg.SWITCH_H / 2 } }
    }
  }

  const maxCellW = cells.reduce((acc, c) => Math.max(acc, c.width), 0)
  const singleRowW = cells.reduce((acc, c) => acc + c.width, 0) + (cells.length - 1) * cfg.H_GAP
  // 一行放得下就必须放一行。分成多行时，每行若只有一个格子都会被居中到同一根中轴线上，
  // 于是「接入交换 → 后排主机」的连线正好穿过前排主机，看上去像它们之间有上下级关系。
  const columns = Math.max(1, Math.floor((cfg.MAX_INNER_W + cfg.H_GAP) / (cfg.CELL_MIN_W + cfg.H_GAP)))
  let innerW = singleRowW <= cfg.MAX_INNER_W
    ? Math.max(cfg.MIN_INNER_W, singleRowW)
    : Math.max(cfg.MIN_INNER_W, columns * (cfg.CELL_MIN_W + cfg.H_GAP) - cfg.H_GAP)
  innerW = Math.min(Math.max(innerW, maxCellW), cfg.MAX_INNER_W)

  // 变宽单元格的 first-fit 分行（等宽列对「一格带 8 台 VM 的宿主机」必然溢出）
  const rows = []
  let current = []
  let currentW = 0
  cells.forEach(cell => {
    if (current.length && currentW + cfg.H_GAP + cell.width > innerW) {
      rows.push({ cells: current, width: currentW })
      current = []
      currentW = 0
    }
    currentW += (current.length ? cfg.H_GAP : 0) + cell.width
    current.push(cell)
  })
  if (current.length) rows.push({ cells: current, width: currentW })

  const local = {}
  local[cluster.switchID] = { x: innerW / 2, y: cfg.CLUSTER_HEADER + cfg.SWITCH_H / 2 }
  let y = cfg.CLUSTER_HEADER + cfg.SWITCH_H + cfg.ROW_GAP
  rows.forEach(row => {
    let x = (innerW - row.width) / 2
    row.cells.forEach(cell => {
      const cx = x + cell.width / 2
      local[cell.node.id] = { x: cx, y: y + cfg.HOST_ICON_H / 2 }
      cell.vms.forEach((entry, i) => {
        const line = Math.floor(i / cfg.VM_PER_LINE)
        const inLine = i % cfg.VM_PER_LINE
        const countInLine = Math.min(cfg.VM_PER_LINE, cell.vms.length - line * cfg.VM_PER_LINE)
        const span = countInLine * (cfg.VM_COL_W + cfg.VM_GAP_X) - cfg.VM_GAP_X
        local[entry.target] = {
          x: cx - span / 2 + inLine * (cfg.VM_COL_W + cfg.VM_GAP_X) + cfg.VM_COL_W / 2,
          y: y + cfg.HOST_ROW_H + line * cfg.VM_LINE_H + cfg.VM_ICON_H / 2
        }
      })
      x += cell.width + cfg.H_GAP
    })
    y += Math.max.apply(null, row.cells.map(c => c.height)) + cfg.ROW_GAP
  })

  const contentHeight = y - cfg.ROW_GAP
  return {
    width: innerW + cfg.CLUSTER_PAD * 2,
    height: contentHeight + cfg.CLUSTER_PAD * 2,
    contentWidth: innerW,
    contentHeight,
    local
  }
}

/**
 * @param {object} graph 后端 /api/topology-graph 返回的 data
 * @returns {{positions: Object, clusters: Object, bounds: {width:number,height:number}}}
 */
export function computeLayout (graph, opts) {
  const cfg = Object.assign({}, LAYOUT, opts)
  const nodes = (graph && graph.nodes) || []
  const edges = (graph && graph.edges) || []
  const clusters = (graph && graph.clusters) || []

  const nodeById = new Map(nodes.map(n => [n.id, n]))
  const positions = {}
  const clusterBoxes = {}

  // 成员按容器分组，保持后端顺序
  const membersByCluster = new Map()
  nodes.forEach(n => {
    if (!n.parent) return
    if (!membersByCluster.has(n.parent)) membersByCluster.set(n.parent, [])
    membersByCluster.get(n.parent).push(n)
  })

  const virtualByCluster = new Map()
  edges.filter(e => e.class === 'virtual').forEach(e => {
    const vm = nodeById.get(e.target)
    if (!vm || !vm.parent) return
    if (!virtualByCluster.has(vm.parent)) virtualByCluster.set(vm.parent, [])
    virtualByCluster.get(vm.parent).push({ source: e.source, target: e.target })
  })

  const clusterMeta = new Map()
  clusters.forEach(c => {
    const members = (membersByCluster.get(c.id) || []).map(n => Object.assign({}, n))
    const switchNode = members.find(m => m.kind === 'switch')
    const box = layoutCluster(
      { id: c.id, switchID: switchNode ? switchNode.id : '__no_switch__' },
      members,
      virtualByCluster.get(c.id) || [],
      cfg
    )
    clusterMeta.set(c.id, { cluster: c, box, memberCount: members.length })
  })

  // 防火墙主干树
  const fwIds = nodes.filter(n => n.kind === 'firewall').map(n => n.id)
  const fwParent = {}
  const fwChildren = new Map(fwIds.map(id => [id, []]))
  const roots = []
  edges.forEach(e => {
    if (e.class !== 'backbone') return
    if (e.source === 'internet') {
      if (fwIds.indexOf(e.target) >= 0) roots.push(e.target)
      return
    }
    if (e.source.indexOf('fw:') === 0 && fwChildren.has(e.target)) {
      fwParent[e.target] = e.source
      fwChildren.get(e.source).push(e.target)
    }
  })
  // 上级缺失的防火墙也提升为根；去重，避免同一棵子树被排两次宽度
  fwIds.forEach(id => { if (!fwParent[id]) roots.push(id) })
  const uniqueRoots = Array.from(new Set(roots)).sort()

  const clustersByFW = new Map(fwIds.map(id => [id, []]))
  const unassigned = []
  clusterMeta.forEach((meta, id) => {
    const owner = meta.cluster.ownFirewallId
    if (owner && clustersByFW.has(owner)) clustersByFW.get(owner).push(id)
    else unassigned.push(id)
  })

  // 按宽度预算把一组条目打包成多行，超出就换行
  const packRows = (items, widthOf, maxW, gap) => {
    const rows = []
    let current = []
    let currentW = 0
    items.forEach(item => {
      const w = widthOf(item)
      if (current.length && currentW + gap + w > maxW) {
        rows.push({ items: current, width: currentW })
        current = []
        currentW = 0
      }
      currentW += (current.length ? gap : 0) + w
      current.push(item)
    })
    if (current.length) rows.push({ items: current, width: currentW })
    return rows
  }

  const subtreeCache = new Map()
  const measure = id => {
    if (subtreeCache.has(id)) return subtreeCache.get(id)
    // 递归兜底：后端已断环，这里再防一层保证任何情况下都能终止
    subtreeCache.set(id, { width: cfg.FW_MIN_SPAN, height: cfg.FW_H, ownRows: [], kidRows: [] })

    const owned = clustersByFW.get(id) || []
    const ownRows = packRows(owned, cid => clusterMeta.get(cid).box.width, cfg.MAX_SPINE_W, cfg.CLUSTER_GAP)
    let ownW = 0
    let ownH = 0
    ownRows.forEach((row, i) => {
      ownW = Math.max(ownW, row.width)
      const rowH = row.items.reduce((acc, cid) => Math.max(acc, clusterMeta.get(cid).box.height), 0)
      ownH += rowH + (i ? cfg.CLUSTER_ROW_GAP : 0)
    })

    const kids = fwChildren.get(id) || []
    // 子防火墙不换行（预算设为 Infinity）：一旦把子防火墙排成多行，
    // 到后排防火墙的主干就必须从中间那排区域框里穿过去，等于凭空画出一条穿过无关网段的线。
    // 换行只用在「同一防火墙下的区域」这一层，那层换行不会产生穿越。
    const kidRows = packRows(kids, k => measure(k).width, Infinity, cfg.FW_GAP)
    let kidW = 0
    let kidH = 0
    kidRows.forEach((row, i) => {
      kidW = Math.max(kidW, row.width)
      const rowH = row.items.reduce((acc, k) => Math.max(acc, measure(k).height), 0)
      kidH += rowH + (i ? cfg.SPINE_ROW_GAP : 0)
    })

    const width = Math.max(ownW, kidW, cfg.FW_MIN_SPAN)
    let height = cfg.FW_H
    if (ownRows.length) height += cfg.FW_TO_CLUSTER + ownH
    if (kidRows.length) height += (ownRows.length ? cfg.CLUSTER_TO_FW_GAP : cfg.FW_TO_CLUSTER) + kidH
    const result = { width, height, ownRows, kidRows }
    subtreeCache.set(id, result)
    return result
  }

  const visit = new Set()
  const place = (id, x, y) => {
    if (visit.has(id)) return
    visit.add(id)
    const m = measure(id)
    const centerX = x + m.width / 2
    positions[id] = { x: centerX, y: y + cfg.FW_H / 2 }
    let cursorY = y + cfg.FW_H / 2

    if (m.ownRows.length) {
      cursorY += cfg.FW_TO_CLUSTER
      m.ownRows.forEach(row => {
        let sx = centerX - row.width / 2
        let rowH = 0
        row.items.forEach(cid => {
          const meta = clusterMeta.get(cid)
          placeCluster(cid, meta, sx, cursorY)
          sx += meta.box.width + cfg.CLUSTER_GAP
          rowH = Math.max(rowH, meta.box.height)
        })
        cursorY += rowH + cfg.CLUSTER_ROW_GAP
      })
      cursorY += cfg.CLUSTER_TO_FW_GAP - cfg.CLUSTER_ROW_GAP
    } else if (m.kidRows.length) {
      cursorY += cfg.FW_TO_CLUSTER
    }

    if (m.kidRows.length) {
      m.kidRows.forEach(row => {
        let sx = centerX - row.width / 2
        let rowH = 0
        row.items.forEach(kid => {
          const km = measure(kid)
          place(kid, sx, cursorY)
          sx += km.width + cfg.FW_GAP
          rowH = Math.max(rowH, km.height)
        })
        cursorY += rowH + cfg.SPINE_ROW_GAP
      })
    }
  }

  const placeCluster = (cid, meta, x, y) => {
    const box = meta.box
    const local = box.local
    const originX = x + cfg.CLUSTER_PAD
    const originY = y + cfg.CLUSTER_PAD
    Object.keys(local).forEach(nodeId => {
      positions[nodeId] = { x: originX + local[nodeId].x, y: originY + local[nodeId].y }
    })
    clusterBoxes[cid] = { x, y, width: box.width, height: box.height }
  }

  // 根也不换行，理由同 kidRows：多排根会让互联网到后排根的干线穿过中间的区域框
  const rootRows = packRows(uniqueRoots, rid => measure(rid).width, Infinity, cfg.ROOT_GAP)
  let rootCursorY = cfg.RANK_GAP
  let spineRight = 0
  rootRows.forEach(row => {
    spineRight = Math.max(spineRight, row.width / 2)
    let sx = -row.width / 2
    row.items.forEach(rid => {
      const rm = measure(rid)
      place(rid, sx, rootCursorY)
      sx += rm.width + cfg.ROOT_GAP
    })
    const rowH = row.items.reduce((acc, rid) => Math.max(acc, measure(rid).height), 0)
    rootCursorY += rowH + cfg.SPINE_ROW_GAP
  })

  // 未挂靠防火墙的区域独立成框，排在主干右侧，不臆造上联
  if (unassigned.length) {
    let uy = cfg.RANK_GAP + cfg.FW_H + cfg.FW_TO_CLUSTER
    const ux = spineRight + cfg.UNASSIGNED_GAP
    unassigned.forEach(cid => {
      const meta = clusterMeta.get(cid)
      placeCluster(cid, meta, ux, uy)
      uy += meta.box.height + cfg.CLUSTER_GAP
    })
  }

  // 整图水平居中到 x=0，让互联网节点正好落在中轴上
  let minX = Infinity
  let maxX = -Infinity
  Object.keys(positions).forEach(id => {
    const p = positions[id]
    if (p.x < minX) minX = p.x
    if (p.x > maxX) maxX = p.x
  })
  Object.keys(clusterBoxes).forEach(cid => {
    const b = clusterBoxes[cid]
    if (b.x < minX) minX = b.x
    if (b.x + b.width > maxX) maxX = b.x + b.width
  })
  if (!isFinite(minX) || !isFinite(maxX)) { minX = 0; maxX = 0 }
  const span = Math.max(maxX - minX, 1)
  const shift = -(minX + span / 2)
  Object.keys(positions).forEach(id => { positions[id].x += shift })
  Object.keys(clusterBoxes).forEach(cid => { clusterBoxes[cid].x += shift })

  let maxY = 0
  Object.keys(positions).forEach(id => { if (positions[id].y > maxY) maxY = positions[id].y })
  Object.keys(clusterBoxes).forEach(cid => {
    const b = clusterBoxes[cid]
    if (b.y + b.height > maxY) maxY = b.y + b.height
  })
  positions.internet = { x: 0, y: cfg.INTERNET_H / 2 }

  return {
    positions,
    clusters: clusterBoxes,
    bounds: { x: minX + shift, y: 0, width: span, height: maxY + cfg.CLUSTER_PAD }
  }
}
