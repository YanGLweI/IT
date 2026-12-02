import request from './request'

// 拓扑图生成Ⅱ：后端推断出的拓扑语义（节点/连线/容器/诊断），坐标仍由前端计算
export function getTopologyGraph() {
  return request.get('/topology-graph')
}
