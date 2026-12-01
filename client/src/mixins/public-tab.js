/**
 * 在新浏览器标签页打开免登录公开页
 *
 * 背景：公开页此前只能从登录页进入（views/login/Login.vue:97），管理员发布表单或
 * 配置指南后，必须先退出登录才能查看公开效果，编辑会话随之丢失。
 *
 * 用法：
 *   import publicTabMixin from '@/mixins/public-tab'
 *   mixins: [publicTabMixin]
 *
 *   openPublicForm(row) {
 *     this.openPublicTab({ name: 'PublicForms', query: { keyword: row.title } })
 *   }
 *
 * 约定（勿改）：
 * - 必须在点击处理函数中「同步」调用，不能排在 await 之后，否则会被浏览器弹窗拦截器拦掉。
 * - 用 $router.resolve 生成 href：query 编码交给 vue-router，router base 变化时调用方无需改。
 * - 目标必须是 router/index.js 中带 meta.public 的路由，否则会被路由守卫弹回 /login。
 * - 带 noopener → window.open 按规范返回 null，不要用返回值判断是否被拦截。
 */
export default {
  methods: {
    openPublicTab(location) {
      const { href } = this.$router.resolve(location)
      window.open(href, '_blank', 'noopener')
    }
  }
}
