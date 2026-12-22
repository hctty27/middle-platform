// 公开的前端运行时配置，生产环境可直接修改，无需重新打包。
// 这里仅放浏览器可见的 URL，禁止存放密钥或数据库凭据。
window.__MIDDLE_PLATFORM_CONFIG__ = {
  apiBaseUrl: '/api/config',
  sdkAdminApiBaseUrl: '/api/sdk',
  sdkServiceApiBaseUrl: '/api/service',
  analyticsApiBaseUrl: '/api/analytics'
}
