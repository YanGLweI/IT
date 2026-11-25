<template>
  <div class="penetration-test">
    <!-- 页面头部 -->
    <div class="page-header">
      <div class="header-left">
        <h2 class="page-title">渗透测试</h2>
        <p class="page-subtitle">管理内部与外部渗透测试报告，跟踪漏洞利用与修复情况</p>
      </div>
      <div class="header-actions">
        <el-button type="primary" size="small" icon="el-icon-upload2" @click="openUpload">上传报告</el-button>
        <el-button type="default" size="small" icon="el-icon-refresh" @click="fetchData" :loading="loading">刷新</el-button>
      </div>
    </div>

    <!-- Tabs -->
    <el-tabs v-model="activeTab" @tab-click="handleTabChange" style="margin-bottom: 16px">
      <el-tab-pane label="内部渗透测试" name="internal" />
      <el-tab-pane label="外部渗透测试" name="external" />
    </el-tabs>

    <!-- 筛选栏 -->
    <div class="filter-bar">
      <el-select v-model="filterYear" placeholder="全部年份" size="small" clearable @change="handleFilterChange" style="width: 120px">
        <el-option v-for="y in yearOptions" :key="y" :label="y + '年'" :value="y" />
      </el-select>
      <el-input v-model="keyword" placeholder="搜索文件名/日期/描述..." size="small" clearable @keyup.enter.native="handleFilterChange" @clear="handleFilterChange" style="width: 220px" />
      <el-button size="small" type="primary" icon="el-icon-search" @click="handleFilterChange">搜索</el-button>
    </div>

    <!-- 数据表格 -->
    <div class="table-card" ref="tableCard" style="margin-top: 12px">
      <div class="table-wrapper">
      <el-table :data="records" stripe v-loading="loading" :max-height="tableMaxHeight">
        <el-table-column type="index" label="#" width="70" align="center" />
        <el-table-column prop="year" label="年份" width="85" align="center" />
        <el-table-column prop="report_date" label="报告日期" width="130" align="center" />
        <el-table-column label="可渗透漏洞数" width="130" align="center">
          <template slot-scope="{ row }">
            <span style="color: #F56C6C; font-weight: bold">{{ row.vuln_count }}</span>
          </template>
        </el-table-column>
        <el-table-column prop="description" label="结果描述" min-width="200" show-overflow-tooltip />
        <el-table-column label="关联漏洞扫描报告" width="320" align="center">
          <template slot-scope="{ row }">
            <template v-if="row.vulnerability_scans && row.vulnerability_scans.length > 0">
              <el-tooltip v-for="vs in row.vulnerability_scans" :key="vs.id" placement="top" effect="dark" :enterable="false">
                <div slot="content">{{ formatVulnScanTooltip(vs) }}</div>
                <el-tag size="mini" style="margin: 2px; cursor: pointer;" @click.native="handlePreviewVulnScan(vs)">
                  {{ formatVulnScanLabel(vs) }}
                </el-tag>
              </el-tooltip>
            </template>
            <span v-else>-</span>
          </template>
        </el-table-column>
        <el-table-column prop="file_name" label="文件名" min-width="180" show-overflow-tooltip />
        <el-table-column label="操作" width="300" fixed="right" align="center">
          <template slot-scope="{ row }">
            <div class="op-btns">
              <el-button size="mini" type="text" icon="el-icon-view" @click="handlePreview(row)">预览</el-button>
              <el-button size="mini" type="text" icon="el-icon-edit" @click="handleEdit(row)">编辑</el-button>
              <el-button size="mini" type="danger" icon="el-icon-delete" @click="handleDelete(row)">删除</el-button>
            </div>
          </template>
        </el-table-column>
      </el-table>
      </div>
    </div>

    <!-- 分页 -->
    <div class="pagination-wrap">
      <el-pagination
        background
        layout="total, sizes, prev, pager, next, jumper"
        :total="total"
        :page-size.sync="pageSize"
        :current-page.sync="page"
        :page-sizes="[5, 10, 20, 50]"
        @size-change="handleSizeChange"
        @current-change="fetchData"
      />
    </div>

    <!-- 上传/编辑弹窗 -->
    <el-dialog class="vault-dialog" :title="isEdit ? '编辑渗透测试报告' : '上传渗透测试报告'" :visible.sync="showUpload" width="680px" :close-on-click-modal="false">
      <el-form :model="uploadForm" ref="uploadFormRef" :rules="uploadRules" label-width="120px">
        <el-row :gutter="16">
          <el-col :span="12">
            <el-form-item label="年份" prop="year">
              <el-input-number v-model="uploadForm.year" :min="2020" :max="2100" :step="1" controls-position="right" style="width: 100%" />
            </el-form-item>
          </el-col>
          <el-col :span="12">
            <el-form-item label="报告日期" prop="report_date">
              <el-date-picker v-model="uploadForm.report_date" type="date" value-format="yyyy-MM-dd" placeholder="选择日期" style="width: 100%" />
            </el-form-item>
          </el-col>
        </el-row>
        <el-form-item label="可渗透漏洞数">
          <el-input-number v-model="uploadForm.vuln_count" :min="0" controls-position="right" style="width: 100%" />
        </el-form-item>
        <el-form-item label="结果描述">
          <el-input v-model="uploadForm.description" type="textarea" :rows="3" placeholder="描述渗透测试结果" />
        </el-form-item>
        <el-form-item label="关联漏洞扫描报告">
          <el-select v-model="uploadForm.vulnerability_scan_ids" multiple collapse-tags placeholder="选择关联的漏洞扫描报告" style="width: 100%" :popper-append-to-body="false" class="vuln-scan-select">
            <el-option v-for="vs in vulnScanOptions" :key="vs.id" :label="formatVulnScanLabel(vs)" :value="vs.id" />
          </el-select>
        </el-form-item>
        <el-form-item label="文件" v-if="!isEdit">
          <el-upload
            ref="uploader"
            action=""
            :auto-upload="false"
            :limit="1"
            accept=".pdf,.docx"
            :on-change="handleFileChange"
            :on-remove="handleFileRemove"
            :file-list="fileList"
            drag
          >
            <i class="el-icon-upload"></i>
            <div class="el-upload__text">拖拽文件到此处，或<em>点击上传</em></div>
            <div slot="tip" class="el-upload__tip">支持 PDF / DOCX 格式文件</div>
          </el-upload>
        </el-form-item>
        <el-alert v-else title="编辑模式下不可更换文件" type="info" :closable="false" show-icon />
      </el-form>
      <span slot="footer">
        <el-button @click="showUpload = false">取消</el-button>
        <el-button type="primary" :loading="uploading" @click="handleUpload">{{ isEdit ? '保存' : '确定上传' }}</el-button>
      </span>
    </el-dialog>

    <!-- 预览弹窗（使用 file-viewer） -->
    <el-dialog class="vault-dialog preview-dialog fv-preview-dialog" title="文件预览" :visible.sync="previewVisible" width="80%" top="3vh" :close-on-click-modal="true">
      <div class="fv-container" style="height: 70vh">
        <div v-if="fvFeature.enabled">
          <FileViewer
            v-if="previewVisible"
            :url="currentFileUrl"
            :name="currentFileName"
            :type="currentFileType"
            :options="fvOptions"
          />
        </div>
        <div v-else class="fv-fallback">
          <p>文件预览功能暂不可用，请下载后查看。</p>
          <el-button type="primary" @click="handleDownloadFromPreview">下载文件</el-button>
        </div>
      </div>
      <span slot="footer">
        <el-button type="primary" size="small" icon="el-icon-download" @click="handleDownloadFromPreview">下载</el-button>
      </span>
    </el-dialog>

    <!-- 双控验证弹窗 -->
    <DualControlDialog ref="dualControl" />
  </div>
</template>

<script>
import {
  getPenetrationTests, createPenetrationTest, updatePenetrationTest, deletePenetrationTest,
  getPenetrationTestPreviewUrl, getPenetrationTestDownloadUrl
} from '@/api/penetration_test'
import { getVulnerabilityScans, getVulnerabilityScanPreviewUrl, getVulnerabilityScanDownloadUrl } from '@/api/vulnerability_scan'
import DualControlDialog from '@/components/DualControlDialog.vue'
import tableHeightMixin from '@/mixins/table-height'
import previewGuardMixin from '@/mixins/preview-guard'
import { FileViewer } from '@file-viewer/vue2.7'
import officePreset from '@file-viewer/preset-office'
import fvFeature from '@/config/fv-feature'
import { formatVulnerabilityPeriod } from '@/utils/vulnerability-scan'

export default {
  name: 'PenetrationTest',
  components: { DualControlDialog, FileViewer },
  mixins: [tableHeightMixin, previewGuardMixin],
  data() {
    const now = new Date()
    return {
      activeTab: 'internal',
      records: [],
      recordsRequestId: 0,
      loading: false,
      page: 1,
      pageSize: 5,
      total: 0,
      filterYear: '',
      keyword: '',
      yearOptions: Array.from({ length: 10 }, (_, i) => now.getFullYear() - i),
      // 上传/编辑
      showUpload: false,
      isEdit: false,
      editingId: null,
      uploading: false,
      uploadForm: {
        test_type: 'internal',
        year: now.getFullYear(),
        report_date: '',
        vuln_count: 0,
        description: '',
        vulnerability_scan_ids: []
      },
      uploadRules: {
        year: [{ required: true, message: '请选择年份', trigger: 'change' }],
        report_date: [{ required: true, message: '请选择报告日期', trigger: 'change' }]
      },
      selectedFile: null,
      fileList: [],
      vulnScanOptions: [],
      vulnScanOptionsRequestId: 0,
      // 预览
      previewVisible: false,
      previewDownloadUrl: '',
      currentFileUrl: '',
      currentFileName: '',
      currentFileType: '',
      currentVulnScanId: null,
      fvFeature: fvFeature
    }
  },
  computed: {
    fvOptions() {
      return {
        preset: officePreset
      }
    }
  },
  mounted() {
    this.fetchData()
  },
  methods: {
    formatVulnerabilityPeriod,
    async fetchData() {
      const requestId = ++this.recordsRequestId
      const testType = this.activeTab
      this.loading = true
      try {
        const params = { page: this.page, page_size: this.pageSize, test_type: testType }
        if (this.filterYear) params.year = this.filterYear
        if (this.keyword) params.keyword = this.keyword
        const res = await getPenetrationTests(params)
        if (requestId !== this.recordsRequestId) return
        this.records = res.data || []
        this.total = res.total || 0
      } catch (e) {
        console.error(e)
      } finally {
        if (requestId === this.recordsRequestId) {
          this.loading = false
          this.$nextTick(() => this.calcTableHeight())
        }
      }
    },
    async fetchVulnScans(scanType) {
      const requestId = ++this.vulnScanOptionsRequestId
      try {
        const pageSize = 100
        let page = 1
        let records = []
        let total = 0
        do {
          const res = await getVulnerabilityScans({ page, page_size: pageSize, scan_type: scanType })
          const batch = res.data || []
          records = records.concat(batch)
          total = res.total || records.length
          if (batch.length === 0 || records.length >= total) break
          page += 1
        } while (true)
        if (this.showUpload && requestId === this.vulnScanOptionsRequestId) {
          this.vulnScanOptions = records
        }
      } catch (e) {
        console.error(e)
      }
    },
    formatVulnScanLabel(vs) {
      const period = formatVulnerabilityPeriod(vs.quarter, vs.report_date)
      const base = `${vs.year}-${period}-${vs.scan_type === 'internal' ? '内部' : '外部'} (${vs.report_date || '无日期'})`
      if (vs.scan_type === 'internal') {
        const regions = (vs.regions || []).map(r => r.name).join(', ')
        return regions ? `${base} | ${regions}` : `${base} | 无区域`
      } else {
        return `${base} | ${vs.external_ip || '无IP'}`
      }
    },
    formatVulnScanTooltip(vs) {
      const lines = [
        `年份: ${vs.year}`,
        `周期: ${formatVulnerabilityPeriod(vs.quarter, vs.report_date)}`,
        `类型: ${vs.scan_type === 'internal' ? '内部' : '外部'}`,
        `报告日期: ${vs.report_date || '无'}`
      ]
      if (vs.scan_type === 'internal') {
        const regions = (vs.regions || []).map(r => r.name).join(', ')
        lines.push(`扫描区域: ${regions || '无'}`)
      } else {
        lines.push(`对外IP: ${vs.external_ip || '无'}`)
      }
      return lines.join('\n')
    },
    handleSizeChange() {
      this.page = 1
      this.fetchData()
    },
    handleFilterChange() {
      this.page = 1
      this.fetchData()
    },
    handleTabChange() {
      this.page = 1
      this.filterYear = ''
      this.keyword = ''
      this.fetchData()
    },
    // 上传/编辑
    openUpload() {
      this.resetUploadForm()
      this.uploadForm.test_type = this.activeTab
      this.vulnScanOptions = []
      this.showUpload = true
      this.fetchVulnScans(this.uploadForm.test_type)
    },
    resetUploadForm() {
      const now = new Date()
      this.isEdit = false
      this.editingId = null
      this.selectedFile = null
      this.fileList = []
      this.uploadForm = {
        test_type: this.activeTab,
        year: now.getFullYear(),
        report_date: '',
        vuln_count: 0,
        description: '',
        vulnerability_scan_ids: []
      }
    },
    handleFileChange(file) {
      this.selectedFile = file.raw
    },
    handleFileRemove() {
      this.selectedFile = null
    },
    handleEdit(row) {
      this.isEdit = true
      this.editingId = row.id
      this.uploadForm = {
        test_type: row.test_type || 'internal',
        year: row.year,
        report_date: row.report_date || '',
        vuln_count: row.vuln_count || 0,
        description: row.description || '',
        vulnerability_scan_ids: (row.vulnerability_scans || []).map(vs => vs.id)
      }
      this.vulnScanOptions = []
      this.showUpload = true
      this.fetchVulnScans(this.uploadForm.test_type)
    },
    async handleUpload() {
      this.$refs.uploadFormRef.validate(async valid => {
        if (!valid) return
        if (!this.isEdit && !this.selectedFile) {
          this.$message.warning('请选择文件')
          return
        }
        this.uploading = true
        try {
          const formData = new FormData()
          formData.append('test_type', this.uploadForm.test_type)
          formData.append('year', this.uploadForm.year)
          formData.append('report_date', this.uploadForm.report_date || '')
          formData.append('vuln_count', this.uploadForm.vuln_count)
          formData.append('description', this.uploadForm.description || '')
          formData.append('vulnerability_scan_ids', this.uploadForm.vulnerability_scan_ids.join(','))
          if (!this.isEdit && this.selectedFile) {
            formData.append('file', this.selectedFile)
          }

          if (this.isEdit) {
            await updatePenetrationTest(this.editingId, formData, await this.$refs.dualControl.open())
            this.$message.success('更新成功')
          } else {
            await createPenetrationTest(formData, await this.$refs.dualControl.open())
            this.$message.success('上传成功')
          }
          this.showUpload = false
          this.fetchData()
        } catch (e) {
          if (e.message !== 'canceled') {
            console.error(e)
            this.$message.error(this.isEdit ? '更新失败' : '上传失败')
          }
        } finally {
          this.uploading = false
        }
      })
    },
    // 预览
    async handlePreview(row) {
      this.previewDownloadUrl = getPenetrationTestDownloadUrl(row.id)
      this.currentFileName = row.file_name || 'unknown_file'
      this.currentFileType = row.file_name ? row.file_name.split('.').pop().toLowerCase() : ''
      const previewUrl = getPenetrationTestPreviewUrl(row.id)
      if (!(await this.checkFileExists(previewUrl))) return
      this.currentFileUrl = previewUrl
      this.currentVulnScanId = null
      this.previewVisible = false
      await this.$nextTick()
      this.previewVisible = true
      await this.$nextTick()
    },
    // 预览漏洞扫描报告
    async handlePreviewVulnScan(vs) {
      this.previewDownloadUrl = getVulnerabilityScanDownloadUrl(vs.id)
      const period = formatVulnerabilityPeriod(vs.quarter, vs.report_date)
      const name = vs.file_name || `漏洞扫描-${vs.year}-${period}-${vs.scan_type === 'internal' ? '内部' : '外部'}`
      this.currentFileName = name
      this.currentFileType = vs.file_name ? vs.file_name.split('.').pop().toLowerCase() : ''
      const previewUrl = getVulnerabilityScanPreviewUrl(vs.id)
      if (!(await this.checkFileExists(previewUrl))) return
      this.currentFileUrl = previewUrl
      this.currentVulnScanId = vs.id
      this.previewVisible = false
      await this.$nextTick()
      this.previewVisible = true
      await this.$nextTick()
    },
    handleDownloadFromPreview() {
      if (!this.previewDownloadUrl) return
      fetch(this.previewDownloadUrl, {
        headers: { 'Authorization': `Bearer ${localStorage.getItem('token')}` }
      }).then(res => res.blob()).then(blob => {
        const url = URL.createObjectURL(blob)
        const a = document.createElement('a')
        a.href = url
        a.download = this.currentFileName || 'download'
        document.body.appendChild(a)
        a.click()
        document.body.removeChild(a)
        URL.revokeObjectURL(url)
      }).catch(() => {
        this.$message.error('下载失败')
      })
    },
    // 删除
    async handleDelete(row) {
      try {
        await this.$confirm('确定要删除该渗透测试报告吗？此操作不可恢复。', '删除确认', {
          confirmButtonText: '确定',
          cancelButtonText: '取消',
          type: 'warning'
        })
        const dualToken = await this.$refs.dualControl.open()
        await deletePenetrationTest(row.id, dualToken)
        this.$message.success('删除成功')
        this.fetchData()
      } catch (e) {
        if (e.message !== 'canceled') console.error(e)
      }
    }
  }
}
</script>

<style scoped>
.penetration-test {
  background: #fff;
  border-radius: 14px;
  border: 1px solid #e2e8f0;
  margin: 20px;
  padding: 24px;
  height: calc(100% - 85px);
  overflow: hidden;
  display: flex;
  flex-direction: column;
}

/* --- 页面头部 --- */
.page-header {
  display: flex;
  justify-content: space-between;
  align-items: center;
  margin-bottom: 20px;
}
.page-title {
  font-size: 20px;
  font-weight: 600;
  color: #1e293b;
  margin: 0;
}
.page-subtitle {
  font-size: 13px;
  color: #64748b;
  margin: 4px 0 0;
}
.header-actions {
  display: flex;
  align-items: center;
  gap: 10px;
}

.table-card {
}

.table-wrapper {
}

/* --- 主按钮 --- */
.header-actions .el-button--primary {
  background: #3b82f6;
  border: none;
  border-radius: 10px;
  padding: 9px 18px;
  font-size: 13px;
  font-weight: 500;
}
.header-actions .el-button--primary:hover {
  background: #2563eb;
}

/* --- 次要按钮 --- */
.header-actions .el-button--default,
.filter-bar .el-button {
  border-radius: 10px;
  border-color: #e2e8f0;
  color: #64748b;
}
.header-actions .el-button--default:hover,
.filter-bar .el-button:hover {
  border-color: #94a3b8;
  color: #1e293b;
}
.filter-bar .el-button--primary {
  background: #3b82f6;
  border: none;
  color: #fff;
}
.filter-bar .el-button--primary:hover {
  background: #2563eb;
  color: #fff;
}

/* --- 操作按钮间距 --- */
.op-btns {
  display: flex;
  gap: 6px;
  justify-content: center;
}

/* 漏洞扫描报告选择器 tag 样式 */
.vuln-scan-select ::v-deep .el-tag {
  max-width: 280px !important;
  overflow: hidden !important;
  text-overflow: ellipsis !important;
}
.vuln-scan-select ::v-deep .el-tag .el-select__tags-text {
  max-width: 240px !important;
  overflow: hidden !important;
  text-overflow: ellipsis !important;
  display: inline-block !important;
  vertical-align: middle;
}
/* 表格中关联漏洞扫描报告的 tag 样式 */
.el-table .el-tag {
  max-width: 280px !important;
  overflow: hidden !important;
  text-overflow: ellipsis !important;
}

/* file-viewer 组件高度修复 - 强制填满容器 */
.fv-container > div {
  height: 100% !important;
}

.fv-container >>> .ff-file-viewer-vue27 {
  height: 100% !important;
}

/* file-viewer 内部工具栏样式覆盖 */
.fv-container >>> .fv-toolbar {
  border-bottom: 1px solid #e2e8f0;
  padding: 8px 12px;
  background: #ffffff;
}

/* 确保滚动正确工作 */
.fv-container >>> .fv-content-wrapper {
  height: calc(100% - 50px);
}

/* 降级方案样式 */
.fv-fallback {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  height: 100%;
  gap: 16px;
  color: #64748b;
}
</style>
