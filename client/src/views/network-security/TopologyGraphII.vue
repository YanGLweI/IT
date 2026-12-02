<template>
  <div class="topology-graph-2" ref="pageRoot">
    <div class="page-header">
      <div class="header-left">
        <h2 class="page-title">拓扑图生成Ⅱ</h2>
        <p class="page-subtitle">按区域网段分框绘制真实链路：防火墙主干 → 区域接入交换 → 主机 → 虚拟机</p>
      </div>
      <div class="header-actions">
        <el-button size="small" icon="el-icon-crop" @click="fitView" :disabled="!hasData">适应画布</el-button>
        <el-button size="small" :type="showAccess ? 'primary' : 'default'" icon="el-icon-share" @click="toggleAccess" :disabled="!hasData">接入连线</el-button>
        <el-button size="small" icon="el-icon-refresh-left" @click="resetView" :disabled="!hasData">重置视图</el-button>
        <el-button size="small" icon="el-icon-refresh" @click="fetchAll" :loading="loading">刷新</el-button>
        <el-button size="small" icon="el-icon-download" @click="exportPNG" :loading="exportingPNG">导出PNG</el-button>
        <el-button size="small" icon="el-icon-download" @click="exportMaskedPNG" :loading="exportingMaskedPNG">导出脱敏PNG</el-button>
        <el-button size="small" icon="el-icon-download" @click="exportPDF" :loading="exporting">导出PDF</el-button>
      </div>
    </div>

    <div class="stat-bar" v-if="hasData">
      <span class="stat-item">区域 <b>{{ stats.clusterCount }}</b></span>
      <span class="stat-item">设备 <b>{{ stats.nodeCount }}</b></span>
      <span class="stat-item">链路 <b>{{ stats.edgeCount }}</b></span>
      <span class="stat-item" v-if="stats.inferredEdgeCount">推断链路 <b>{{ stats.inferredEdgeCount }}</b></span>
      <span class="stat-item warn" v-if="stats.diagnosticCount" @click="showDiagnostics = !showDiagnostics">
        数据异常 <b>{{ stats.diagnosticCount }}</b><i :class="showDiagnostics ? 'el-icon-arrow-up' : 'el-icon-arrow-down'"></i>
      </span>
      <span class="stat-item muted" v-if="stats.wanUnlinked">{{ stats.wanUnlinked }} 条专线/VPN 未能关联到台账设备</span>
    </div>

    <div class="legend-bar" v-if="hasData">
      <span class="legend-item" v-for="item in legend" :key="item.key">
        <img v-if="item.icon" class="legend-icon" :class="{ inferred: item.inferred }" :src="item.icon" alt="">
        <i v-if="item.swatch" class="legend-swatch" :style="swatchStyle(item)"></i>
        <i v-if="item.line" class="legend-line" :style="lineStyle(item.line)"></i>
        {{ item.label }}
      </span>
      <span class="legend-tip">区域框为网段边界（虚线表示未挂靠防火墙或推断关系）；滚轮缩放、拖动平移</span>
    </div>

    <div class="diag-panel" v-if="showDiagnostics && hasData">
      <div class="diag-row diag-head">
        <span class="diag-code">代码</span><span class="diag-entity">对象</span><span class="diag-detail">说明</span>
      </div>
      <div class="diag-row" v-for="(d, i) in diagnostics" :key="i">
        <span class="diag-code">{{ d.code }}</span>
        <span class="diag-entity">{{ d.entity }}</span>
        <span class="diag-detail">{{ d.detail }}</span>
      </div>
    </div>

    <div class="chart-wrap" v-show="hasData">
      <div ref="cyRef" class="cy-container"></div>
      <div class="zoom-controls">
        <el-tooltip content="放大" placement="left"><button class="zoom-btn" @click="zoomIn">+</button></el-tooltip>
        <el-tooltip content="缩小" placement="left"><button class="zoom-btn" @click="zoomOut">−</button></el-tooltip>
      </div>
      <div class="cy-tooltip" v-show="tooltip.visible" :style="{ left: tooltip.x + 'px', top: tooltip.y + 'px' }" v-html="tooltip.html"></div>
    </div>

    <el-empty v-if="!loading && !hasData" description="暂无拓扑数据，请先在《拓扑关系配置》中配置防火墙与区域挂靠关系" />
  </div>
</template>

<script>
import cytoscape from 'cytoscape'
import { jsPDF } from 'jspdf'
import { getTopologyGraph } from '@/api/topology_graph'
import { computeLayout, LAYOUT } from '@/utils/topologyLayout'
import {
  INTERNET_SYMBOL, firewallSymbol, switchSymbol, osSymbol,
  regionColors, legendEntries
} from '@/utils/topologySymbols'

// 导出时约束画布最长边，既保证清晰度又不撞浏览器 canvas 面积上限
// 导出分辨率策略：以「文字可读」为准，而不是把整图硬塞进某个固定边长。
// 之前只限长边 5200px，拓扑展宽到 ~9860 单位后 scale 掉到 0.53，
// 9px 的节点字号只剩 4.7px，导出的 PNG 一放大就全是糊的。
const EXPORT_MAX_SIDE = 14000   // 单边上限，避开浏览器 canvas 最大尺寸限制
const EXPORT_MAX_PIXELS = 120e6 // 面积上限，防止 canvas 内存爆掉
const EXPORT_MAX_SCALE = 2.4

export default {
  name: 'TopologyGraphII',
  data() {
    return {
      loading: false,
      exporting: false,
      exportingPNG: false,
      exportingMaskedPNG: false,
      showDiagnostics: false,
      // 区域内默认不画接入连线：主机在区域框内本身就表示挂在该机段的接入交换机上，
      // 30+ 条下探线只是把框这件事重画一遍，反而把虚拟化关系淹掉
      showAccess: false,
      graph: { nodes: [], edges: [], clusters: [], diagnostics: [], stats: {} },
      layout: { positions: {}, clusters: {} },
      tooltip: { visible: false, x: 0, y: 0, html: '' }
    }
  },
  created() {
    // cytoscape 实例与 ResizeObserver 不进 data：Vue 2 会给它们套上响应式 getter，
    // 既拖慢渲染也可能干扰库内部逻辑。它们不参与模板渲染，无需响应式。
    this.cy = null
    this.resizeObserver = null
    this.resizeFrame = null
  },
  computed: {
    hasData() {
      return (this.graph.nodes || []).length > 1
    },
    stats() {
      return this.graph.stats || {}
    },
    diagnostics() {
      return this.graph.diagnostics || []
    },
    legend() {
      // 图例必须跟着实际绘制内容走，否则等于在图上标注一条根本不存在的线
      return legendEntries().filter(e => this.showAccess || e.key !== 'access')
    }
  },
  mounted() {
    this.fetchAll()
    // 容器尺寸变化后必须让 cytoscape 重算，否则画布停留在旧的 0×0 或旧尺寸。
    // 回调里不能同步动 DOM：cytoscape 的 resize() 会往被观察子树写像素样式，
    // 于是回调自己又触发一次通知，浏览器抛出 "ResizeObserver loop completed with
    // undelivered notifications"，dev-server 的错误浮层会把它升级成整屏报错。
    // 用 rAF 把同一帧内的多次通知合并成一次即可断掉回环。
    if (typeof ResizeObserver !== 'undefined' && this.$refs.cyRef) {
      this.resizeObserver = new ResizeObserver(() => {
        if (this.resizeFrame) return // 本帧已排过，直接忽略后续通知
        this.resizeFrame = requestAnimationFrame(() => {
          this.resizeFrame = null
          const cy = this.cy
          const el = this.$refs.cyRef
          if (!cy || !el) return
          // 尺寸没实际变化就不动，也不重新 fit，避免切换面板时视角跳动
          if (Math.abs(el.clientWidth - cy.width()) < 1 && Math.abs(el.clientHeight - cy.height()) < 1) return
          cy.resize()
        })
      })
      this.resizeObserver.observe(this.$refs.cyRef)
    }
  },
  beforeDestroy() {
    if (this.resizeFrame) {
      cancelAnimationFrame(this.resizeFrame)
      this.resizeFrame = null
    }
    this.destroyCy()
    if (this.resizeObserver) {
      this.resizeObserver.disconnect()
      this.resizeObserver = null
    }
  },
  methods: {
    async fetchAll() {
      this.loading = true
      try {
        const res = await getTopologyGraph()
        this.graph = res.data || { nodes: [], edges: [], clusters: [], diagnostics: [] }
        this.layout = computeLayout(this.graph)
        await this.$nextTick()
        this.renderGraph()
      } catch (e) {
        console.error(e)
      } finally {
        this.loading = false
      }
    },
    destroyCy() {
      if (this.cy) {
        this.cy.destroy()
        this.cy = null
      }
    },
    renderGraph() {
      if (!this.$refs.cyRef) return
      this.destroyCy()
      this.cy = cytoscape({
        container: this.$refs.cyRef,
        elements: this.buildElements(false),
        style: this.buildStyle(),
        // 必须显式声明 preset：不写 layout 时 cytoscape 默认跑 grid，会把算好的坐标全部覆盖掉。
        // fit 挂在 stop 上而不是 ready 上：区域容器是复合节点，其尺寸要等子节点全部测量完才最终确定，
        // 在 ready 时取 boundingBox 会拿到偏小的值，导致首屏只放大到局部、右侧被裁切。
        layout: {
          name: 'preset',
          fit: false,
          stop: () => {
            requestAnimationFrame(() => requestAnimationFrame(() => {
              if (this.cy) this.cy.fit(undefined, 40)
            }))
          }
        },
        // 只读自动布局，禁用节点拖拽与框选，避免误操作把确定性布局改乱
        boxSelectionEnabled: false,
        selectionType: 'single',
        autounselectify: true
      })
      this.cy.on('mouseover', 'node', this.onNodeOver)
      this.cy.on('mouseout', 'node', this.hideTooltip)
      this.cy.on('pan zoom drag', this.hideTooltip)
    },
    // 区域容器必须先于子元素加入，否则 cytoscape 找不到 parent 会报错
    buildElements(masked) {
      const els = []
      const positions = this.layout.positions || {}
      const boxes = this.layout.clusters || {}
      ;(this.graph.clusters || []).forEach(c => {
        const colors = regionColors(c.networkLevel)
        const box = boxes[c.id]
        const center = box ? { x: box.x + box.width / 2, y: box.y + box.height / 2 } : { x: 0, y: 0 }
        els.push({
          group: 'nodes',
          data: {
            id: c.id,
            label: this.clusterLabel(c, masked),
            bg: colors.fill,
            border: colors.border,
            labelColor: colors.label,
            // 标题宽度跟随容器实际宽度：继承基础 node 的 132 会把「名字 · CIDR · L级 · 数量」
            // 折成三行并顶出虚线框上沿
            labelMaxW: Math.max(180, Math.round((box.width || 240) - 24))
          },
          position: center,
          classes: ['cluster', 'level-' + (c.networkLevel || 0), c.unassigned ? 'unassigned' : ''].filter(Boolean).join(' ')
        })
      })
      ;(this.graph.nodes || []).forEach(n => {
        els.push({
          group: 'nodes',
          data: {
            id: n.id,
            parent: n.parent || undefined,
            label: this.nodeLabel(n, masked),
            icon: this.iconFor(n),
            tip: this.nodeTooltip(n)
          },
          position: positions[n.id] || { x: 0, y: 0 },
          classes: ['kind-' + n.kind, n.inferred ? 'inferred' : '', n.invalid ? 'invalid' : '', n.ipValid === false ? 'badip' : ''].filter(Boolean).join(' ')
        })
      })
      ;(this.graph.edges || []).forEach(e => {
        els.push({
          group: 'edges',
          data: { id: e.id, source: e.source, target: e.target, label: e.label || '', cls: e.class },
          classes: ['class-' + e.class, e.confidence < 0.6 ? 'lowconf' : ''].filter(Boolean).join(' ')
        })
      })
      return els
    },
    buildStyle() {
      return [
        {
          selector: 'node',
          style: {
            width: 34,
            height: 34,
            'background-color': '#ffffff',
            'background-image': 'data(icon)',
            'background-fit': 'contain',
            'background-width': '92%',
            'background-height': '92%',
            'border-width': 0,
            label: 'data(label)',
            'text-wrap': 'wrap',
            'text-max-width': 132,
            'text-valign': 'bottom',
            'text-halign': 'center',
            'text-margin-y': 4,
            'font-size': 9,
            'color': '#1e293b',
            'text-background-color': '#f8fafc',
            'text-background-opacity': 0.9,
            'text-background-padding': '2px',
            'text-background-shape': 'roundrectangle',
            'text-border-color': '#e2e8f0',
            'text-border-width': 1,
            'text-border-opacity': 1,
            'z-index-compare': 'auto'
          }
        },
        // 区域容器：尺寸由子节点推导，width/height 只是最小值
        {
          selector: 'node.cluster',
          style: {
            width: 340,
            height: 120,
            // 标题最长约 300px（名字 · CIDR · L级 · 数量），而 cytoscape 只按子节点实际宽度收缩，
            // 设备少的区域会窄到标题放不下而折行顶出框，所以给一个够用的最小宽度
            'min-width': 340,
            'min-height': 120,
            shape: 'round-rectangle',
            'background-color': 'data(bg)',
            'background-opacity': 0.6,
            'background-image': 'none',
            'border-width': 1.5,
            'border-style': 'dashed',
            'border-color': 'data(border)',
            'compound-sizing-wrt-labels': 'include',
            // padding 不能为 0：cytoscape 会把手容器紧贴到「图标」包围盒，
            // 两行标签就会溢出虚线边框，看起来像被裁掉。这里留出真实内边距。
            padding: '28px',
            'text-valign': 'top',
            'text-halign': 'center',
            'text-margin-y': 6,
            'text-max-width': 'data(labelMaxW)',
            'font-size': 11,
            'font-weight': 600,
            'color': 'data(labelColor)',
            'text-background-opacity': 0,
            'text-border-width': 0,
            // 边默认画在节点下方，但复合节点场景有例外，这里强制把容器标题抬到上层
            'z-index-compare': 'manual',
            'z-index': 20
          }
        },
        {
          selector: 'node.kind-internet',
          style: { width: LAYOUT.INTERNET_W, height: LAYOUT.INTERNET_H, 'font-size': 12, 'font-weight': 600 }
        },
        {
          selector: 'node.kind-firewall',
          style: { width: LAYOUT.FW_W, height: LAYOUT.FW_H, 'font-size': 11, 'font-weight': 600 }
        },
        {
          selector: 'node.kind-switch',
          style: { width: LAYOUT.SWITCH_W, height: LAYOUT.SWITCH_H }
        },
        {
          selector: 'node.kind-host',
          style: { width: LAYOUT.HOST_W, height: LAYOUT.HOST_ICON_H, 'text-max-width': 132 }
        },
        {
          selector: 'node.kind-vm',
          style: { width: LAYOUT.VM_W, height: LAYOUT.VM_ICON_H, 'font-size': 8, 'text-max-width': 126 }
        },
        // 推断实体统一加虚线描边，一眼能和台账设备区分开
        {
          selector: 'node.inferred',
          style: { 'border-width': 1.5, 'border-style': 'dashed', 'border-color': '#0891b2', 'border-opacity': 1 }
        },
        { selector: 'node.kind-vm.inferred', style: { 'border-color': '#a855f7' } },
        {
          selector: 'node.invalid',
          style: { 'border-width': 1.5, 'border-style': 'dashed', 'border-color': '#94a3b8', 'border-opacity': 1, 'text-opacity': 0.65 }
        },
        { selector: 'node.badip', style: { 'text-border-color': '#fca5a5' } },
        {
          selector: 'edge',
          style: {
            width: 1.2,
            'line-color': '#94a3b8',
            // curve-style 默认 haystack，而 haystack 对连到复合父节点的边非法，必须显式覆盖
            'curve-style': 'straight',
            'target-arrow-shape': 'none',
            label: 'data(label)',
            'font-size': 8,
            'text-rotation': 'autorotate',
            'text-background-color': '#ffffff',
            'text-background-opacity': 0.9,
            'text-background-padding': '2px',
            'text-wrap': 'wrap',
            'text-max-width': 90
          }
        },
        {
          // 主干用 taxi 竖向，转折比例 15% 是实测扫出来的最优值（10%~15% 只穿 1 个框，
          // 20%~45% 会穿 6 个）。无法降到 0：父级自己的区域框与子防火墙的下探 x 落在同一段
          // 横向区间里，任何单一比例都至少有一处穿越，彻底消除需要预留竖向走线通道。
          // 因此把主干抬到节点之上，让这一处穿越读作「干线跨过网段」而不是「连到某台设备」。
          selector: 'edge.class-backbone',
          style: {
            width: 3,
            'line-color': '#475569',
            'curve-style': 'taxi',
            'taxi-direction': 'vertical',
            'taxi-turn': '15%',
            'taxi-radius': 14,
            'z-index-compare': 'manual',
            'z-index': 30
          }
        },
        {
          selector: 'edge.class-downlink',
          style: {
            width: 2,
            'line-color': '#0891b2',
            'curve-style': 'taxi',
            'taxi-direction': 'vertical',
            'taxi-turn': '45%',
            'taxi-radius': 12
          }
        },
        {
          // 接入线走「总线」而不是放射斜线：所有接入边共享同一个源（区域接入交换），
          // 固定转折距离使它们在交换机下方同一高度折成水平段，再垂直下探到各主机。
          // 默认不绘制（display:none），由头部「接入连线」开关切换；边仍然留在图模型里，
          // 只是不画，因此切换不需要重建实例、也不会丢视口。
          selector: 'edge.class-access',
          style: {
            width: 1.2,
            'line-color': '#94a3b8',
            'curve-style': 'taxi',
            'taxi-direction': 'vertical',
            'taxi-turn': '34px',
            'taxi-radius': 6,
            display: this.showAccess ? 'element' : 'none'
          }
        },
        {
          selector: 'edge.class-virtual',
          style: { width: 1.2, 'line-color': '#a855f7', 'line-style': 'dashed', 'curve-style': 'straight' }
        },
        {
          selector: 'edge.class-wan',
          style: { width: 2, 'line-color': '#f59e0b', 'line-style': 'dashed', 'curve-style': 'round-segments', 'segment-radii': [24] }
        },
        { selector: 'edge.lowconf', style: { 'line-style': 'dashed', 'line-opacity': 0.8 } }
      ]
    },
    iconFor(n) {
      if (n.kind === 'internet') return INTERNET_SYMBOL
      if (n.kind === 'firewall') return firewallSymbol(n.invalid)
      if (n.kind === 'switch') return switchSymbol()
      return osSymbol(n.osName, n.kind === 'vm')
    },
    nodeLabel(n, masked) {
      if (masked && n.kind !== 'internet' && n.kind !== 'switch') return n.label
      if (n.ip) return n.label + '\n' + n.ip
      return n.label
    },
    clusterLabel(c, masked) {
      const parts = [c.name]
      if (!masked && c.subnet) parts.push(c.subnet)
      parts.push('L' + (c.networkLevel || 0))
      parts.push(c.assetCount + ' 台')
      return parts.join('  ·  ')
    },
    nodeTooltip(n) {
      const clusters = this.graph.clusters || []
      if (n.kind === 'internet') return '互联网（虚拟根节点）'
      if (n.kind === 'firewall') {
        return '防火墙：' + n.label + '<br/>IP：' + (n.ip || '无')
      }
      if (n.kind === 'switch') {
        const c = clusters.find(x => x.id === n.parent) || {}
        return '推断节点：依据区域子网 ' + (c.subnet || '未登记') + ' 与上级防火墙网关 ' + (c.gateway || '未登记') +
          ' 推断的接入层设备，非台账资产<br/>上级：' + (c.ownFirewallId ? String(c.ownFirewallId).replace('fw:', '防火墙 #') : '无')
      }
      let html = (n.kind === 'vm' ? '虚拟机：' : '资产：') + n.label + '<br/>IP：' + (n.ip || '无')
      if (n.ipValid === false) html += '<br/><b>IP 无法解析，未参与网段推断</b>'
      if (n.osName) html += '<br/>系统：' + n.osName
      return html
    },
    onNodeOver(evt) {
      const tip = evt.target.data('tip')
      if (!tip) return
      const rect = this.$refs.cyRef.getBoundingClientRect()
      this.tooltip.html = tip
      this.tooltip.x = Math.min(evt.renderedPosition.x + 14, rect.width - 260)
      this.tooltip.y = evt.renderedPosition.y + 14
      this.tooltip.visible = true
    },
    hideTooltip() {
      this.tooltip.visible = false
    },
    fitView() {
      if (this.cy) this.cy.fit(undefined, 40)
    },
    toggleAccess() {
      this.showAccess = !this.showAccess
      // 只切 display，不重建实例：保留当前缩放与平移
      if (this.cy) this.cy.edges('.class-access').style('display', this.showAccess ? 'element' : 'none')
    },
    resetView() {
      if (!this.cy) return
      this.cy.animate({ fit: { eles: this.cy.elements(), padding: 40 } }, { duration: 240 })
    },
    zoomIn() {
      if (this.cy) this.cy.zoom({ level: this.cy.zoom() * 1.25, renderedPosition: { x: this.cy.width() / 2, y: this.cy.height() / 2 } })
    },
    zoomOut() {
      if (this.cy) this.cy.zoom({ level: this.cy.zoom() / 1.25, renderedPosition: { x: this.cy.width() / 2, y: this.cy.height() / 2 } })
    },
    swatchStyle(item) {
      const colors = regionColors(item.level)
      return { borderColor: colors.border, backgroundColor: colors.fill }
    },
    lineStyle(line) {
      return {
        borderTopWidth: line.width + 'px',
        borderTopStyle: line.dashed ? 'dashed' : 'solid',
        borderTopColor: line.color
      }
    },
    // 预加载图标：cytoscape 3.x 没有 imagesLoaded，data URI 图片要等 load 事件才会被绘制，
    // 不预热就截图会得到只有连线和方框的图。
    preloadIcons(urls) {
      return Promise.all(Array.from(new Set(urls)).map(url => new Promise(resolve => {
        const img = new Image()
        const done = () => resolve()
        img.onload = done
        img.onerror = done
        img.src = url
        if (img.complete) done()
      })))
    },
    loadImage(src) {
      return new Promise((resolve, reject) => {
        const img = new Image()
        img.onload = () => resolve(img)
        img.onerror = () => reject(new Error('图例图标加载失败'))
        img.src = src
      })
    },
    // cytoscape 的 png() 只输出画布内容，而图例是页面上的 DOM，不单独合成就会丢。
    // cytoscape 也没有 ECharts 那种 graphic 图层，所以在导出位图上重绘一遍图例。
    async composeLegend(graphDataURL) {
      const base = await this.loadImage(graphDataURL)
      const entries = this.legend
      // 图例字号按导出图宽度取值，而不是按模型的绘制倍率：
      // 拓扑铺到上万像素宽时，跟着倍率算出来的字号只有二十几像素，
      // 图例缩在左上角一条细缝里，跟整张图完全不成比例
      const fontPx = Math.min(80, Math.max(26, Math.round(base.width / 100)))
      const iconPx = Math.round(fontPx * 1.55)
      const textOffset = Math.round(fontPx * 0.45)
      const gap = Math.round(fontPx * 1.4)
      const lineH = Math.round(fontPx * 2.6)
      const pad = Math.round(fontPx * 1.1)
      const fontSpec = '500 ' + fontPx + 'px "Helvetica Neue", Arial, sans-serif'

      const measure = document.createElement('canvas').getContext('2d')
      measure.font = fontSpec
      const widths = entries.map(e => iconPx + textOffset + Math.ceil(measure.measureText(e.label).width))

      // 按导出宽度自动换行：图例条数固定但导出宽度随拓扑规模变化
      const maxRowW = base.width - pad * 2
      const rows = []
      let row = []
      let rowW = 0
      entries.forEach((e, i) => {
        if (row.length && rowW + gap + widths[i] > maxRowW) {
          rows.push({ items: row, width: rowW })
          row = []
          rowW = 0
        }
        rowW += (row.length ? gap : 0) + widths[i]
        row.push({ e, w: widths[i] })
      })
      if (row.length) rows.push({ items: row, width: rowW })

      const bandH = pad * 2 + rows.length * lineH
      const canvas = document.createElement('canvas')
      canvas.width = base.width
      canvas.height = base.height + bandH
      const ctx = canvas.getContext('2d')
      ctx.fillStyle = '#ffffff'
      ctx.fillRect(0, 0, canvas.width, canvas.height)
      ctx.drawImage(base, 0, bandH)
      ctx.strokeStyle = '#e2e8f0'
      ctx.lineWidth = Math.max(1, Math.round(fontPx / 14))
      ctx.beginPath()
      ctx.moveTo(0, bandH - ctx.lineWidth / 2)
      ctx.lineTo(canvas.width, bandH - ctx.lineWidth / 2)
      ctx.stroke()

      ctx.textBaseline = 'middle'
      ctx.font = fontSpec
      let y = pad
      for (const r of rows) {
        let x = pad
        for (const item of r.items) {
          const it = item.e
          const midY = y + lineH / 2
          if (it.icon) {
            const im = await this.loadImage(it.icon)
            const ih = Math.max(1, Math.round(iconPx * im.naturalHeight / im.naturalWidth))
            ctx.drawImage(im, x, midY - ih / 2, iconPx, ih)
            if (it.inferred) {
              ctx.save()
              ctx.strokeStyle = '#0891b2'
              ctx.setLineDash([4, 3])
              ctx.lineWidth = Math.max(1, fontPx / 12)
              ctx.strokeRect(x - 2, midY - ih / 2 - 2, iconPx + 4, ih + 4)
              ctx.restore()
            }
          } else if (it.swatch) {
            const colors = regionColors(it.level)
            const sw = iconPx
            const sh = Math.max(1, Math.round(iconPx * 0.66))
            ctx.save()
            ctx.setLineDash([5, 4])
            ctx.lineWidth = Math.max(1.5, fontPx / 11)
            ctx.strokeStyle = colors.border
            ctx.fillStyle = colors.fill
            ctx.fillRect(x, midY - sh / 2, sw, sh)
            ctx.strokeRect(x, midY - sh / 2, sw, sh)
            ctx.restore()
          } else if (it.line) {
            ctx.save()
            ctx.strokeStyle = it.line.color
            ctx.lineWidth = Math.max(1.5, it.line.width * fontPx / 11)
            if (it.line.dashed) ctx.setLineDash([6, 4])
            ctx.beginPath()
            ctx.moveTo(x, midY)
            ctx.lineTo(x + iconPx, midY)
            ctx.stroke()
            ctx.restore()
          }
          ctx.fillStyle = '#334155'
          ctx.fillText(it.label, x + iconPx + textOffset, midY)
          x += item.w + gap
        }
        y += lineH
      }
      return canvas.toDataURL('image/png')
    },
    async renderExportImage(masked) {
      const container = document.createElement('div')
      container.style.cssText = 'position:fixed;left:-9999px;top:0;width:1800px;height:1200px;'
      document.body.appendChild(container)
      let off = null
      try {
        await this.preloadIcons((this.graph.nodes || []).map(n => this.iconFor(n)))
        off = cytoscape({
          container,
          elements: this.buildElements(masked),
          style: this.buildStyle(),
          layout: { name: 'preset' },
          boxSelectionEnabled: false,
          autounselectify: true
        })
        await new Promise(resolve => off.ready(resolve))
        await this.preloadIcons((this.graph.nodes || []).map(n => this.iconFor(n)))
        await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)))
        const bb = off.elements().boundingBox()
        if (!bb || !bb.w || !bb.h) throw new Error('拓扑图为空，导出中止')
        // 取「边长上限」与「面积上限」里更小的那个作为放大倍数；
        // 不再设 0.4 的下限，那正是把字号压到不可读的原因
        const bySide = EXPORT_MAX_SIDE / Math.max(bb.w, bb.h)
        const byArea = Math.sqrt(EXPORT_MAX_PIXELS / (bb.w * bb.h))
        const scale = Math.min(bySide, byArea, EXPORT_MAX_SCALE)
        const graphOnly = off.png({ full: true, scale, bg: '#ffffff', output: 'base64uri' })
        return this.composeLegend(graphOnly)
      } finally {
        // 异常路径也必须销毁，否则每次失败都会泄漏一个 canvas 实例
        if (off) off.destroy()
        container.remove()
      }
    },
    dateStr() {
      const d = new Date()
      const p = v => String(v).padStart(2, '0')
      return d.getFullYear() + '-' + p(d.getMonth() + 1) + '-' + p(d.getDate())
    },
    download(dataURL, filename) {
      const a = document.createElement('a')
      a.href = dataURL
      a.download = filename
      document.body.appendChild(a)
      a.click()
      a.remove()
    },
    async exportPNG() {
      this.exportingPNG = true
      try {
        const url = await this.renderExportImage(false)
        this.download(url, '网络拓扑图Ⅱ-' + this.dateStr() + '.png')
      } catch (e) {
        console.error(e)
        this.$message.error('导出 PNG 失败：' + (e.message || e))
      } finally {
        this.exportingPNG = false
      }
    },
    async exportMaskedPNG() {
      this.exportingMaskedPNG = true
      try {
        const url = await this.renderExportImage(true)
        this.download(url, '网络拓扑图Ⅱ-脱敏-' + this.dateStr() + '.png')
      } catch (e) {
        console.error(e)
        this.$message.error('导出脱敏 PNG 失败：' + (e.message || e))
      } finally {
        this.exportingMaskedPNG = false
      }
    },
    async exportPDF() {
      this.exporting = true
      try {
        const url = await this.renderExportImage(false)
        const img = await new Promise((resolve, reject) => {
          const i = new Image()
          i.onload = () => resolve(i)
          i.onerror = reject
          i.src = url
        })
        // A4 横向，等比留白居中，避免宽幅拓扑被裁切
        // compress 必须开：默认不压缩会把整张 PNG 原样塞进 PDF，单页能涨到十几 MB
        const pdf = new jsPDF({ orientation: 'landscape', unit: 'mm', format: 'a4', compress: true })
        const pageW = pdf.internal.pageSize.getWidth()
        const pageH = pdf.internal.pageSize.getHeight()
        const margin = 10
        const boxW = pageW - margin * 2
        const boxH = pageH - margin * 2
        const ar = img.width / img.height
        let w = boxW
        let h = boxW / ar
        if (h > boxH) {
          h = boxH
          w = boxH * ar
        }
        pdf.addImage(url, 'PNG', (pageW - w) / 2, (pageH - h) / 2, w, h)
        pdf.save('网络拓扑图Ⅱ-' + this.dateStr() + '.pdf')
      } catch (e) {
        console.error(e)
        this.$message.error('导出 PDF 失败：' + (e.message || e))
      } finally {
        this.exporting = false
      }
    }
  }
}
</script>

<style scoped>
.topology-graph-2 {
  background: #fff;
  border-radius: 14px;
  border: 1px solid #e2e8f0;
  margin: 20px;
  padding: 24px;
  height: calc(100% - 85px);
  display: flex;
  flex-direction: column;
  box-sizing: border-box;
}
.page-header {
  display: flex;
  justify-content: space-between;
  align-items: flex-start;
  gap: 16px;
}
.page-title {
  margin: 0;
  font-size: 18px;
  font-weight: 600;
  color: #1e293b;
}
.page-subtitle {
  margin: 4px 0 0;
  font-size: 12px;
  color: #64748b;
}
.header-actions {
  display: flex;
  gap: 8px;
  flex-wrap: wrap;
}
.stat-bar {
  display: flex;
  gap: 18px;
  align-items: center;
  margin-top: 14px;
  padding: 8px 12px;
  background: #f8fafc;
  border: 1px solid #e2e8f0;
  border-radius: 8px;
  font-size: 12px;
  color: #475569;
}
.stat-item b {
  color: #0f172a;
  margin-left: 4px;
}
.stat-item.warn {
  cursor: pointer;
  color: #b45309;
}
.stat-item.warn b {
  color: #b45309;
}
.stat-item.muted {
  color: #94a3b8;
}
.legend-bar {
  display: flex;
  flex-wrap: wrap;
  gap: 8px 16px;
  align-items: center;
  margin-top: 12px;
  font-size: 12px;
  color: #64748b;
}
.legend-item {
  display: inline-flex;
  align-items: center;
  gap: 5px;
}
.legend-icon {
  width: 16px;
  height: 16px;
  object-fit: contain;
}
.legend-icon.inferred {
  outline: 1px dashed #0891b2;
  outline-offset: 1px;
}
.legend-swatch {
  width: 18px;
  height: 12px;
  border-radius: 3px;
  border: 1.5px dashed;
  display: inline-block;
}
.legend-line {
  width: 22px;
  height: 0;
  display: inline-block;
}
.legend-tip {
  color: #94a3b8;
  margin-left: auto;
}
.diag-panel {
  margin-top: 10px;
  max-height: 180px;
  overflow: auto;
  border: 1px solid #fde68a;
  background: #fffbeb;
  border-radius: 8px;
  font-size: 12px;
}
.diag-row {
  display: grid;
  grid-template-columns: 190px 120px 1fr;
  gap: 10px;
  padding: 5px 12px;
  border-bottom: 1px solid #fef3c7;
}
.diag-head {
  font-weight: 600;
  color: #92400e;
  background: #fef3c7;
}
.diag-code {
  font-family: ui-monospace, Menlo, monospace;
  color: #b45309;
}
.diag-entity {
  color: #64748b;
}
.chart-wrap {
  position: relative;
  flex: 1;
  min-height: 420px;
  margin-top: 12px;
}
.cy-container {
  width: 100%;
  height: 100%;
  border: 1px solid #e2e8f0;
  border-radius: 10px;
  background: #fcfdfe;
}
.zoom-controls {
  position: absolute;
  right: 12px;
  bottom: 12px;
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.zoom-btn {
  width: 30px;
  height: 30px;
  border: 1px solid #e2e8f0;
  border-radius: 8px;
  background: #fff;
  color: #475569;
  font-size: 16px;
  line-height: 1;
  cursor: pointer;
}
.zoom-btn:hover {
  border-color: #94a3b8;
  color: #0f172a;
}
.cy-tooltip {
  position: absolute;
  pointer-events: none;
  max-width: 260px;
  padding: 7px 10px;
  border-radius: 7px;
  background: rgba(15, 23, 42, 0.94);
  color: #f8fafc;
  font-size: 12px;
  line-height: 1.6;
  z-index: 10;
}
</style>
