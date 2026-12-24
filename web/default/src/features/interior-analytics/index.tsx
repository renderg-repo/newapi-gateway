import { useCallback, useEffect, useMemo, useState } from 'react'
import { Download, RefreshCw } from 'lucide-react'
import { toast } from 'sonner'
import { SectionPageLayout } from '@/components/layout'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Progress } from '@/components/ui/progress'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { api } from '@/lib/api'

interface InteriorAnalyticsSummary {
  overview: {
    uv: number
    page_views: number
    tasks_total: number
    tasks_success: number
    success_rate: number
    video_total: number
    video_success: number
    image_total: number
    image_success: number
    real_image_tasks: number
    sample_tasks: number
    real_image_rate: number
    downloads: number
    download_users: number
    image_to_video_clicks: number
    auth_modal_opens: number
    converted_users: number
    avg_video_duration_sec: number
    avg_image_duration_sec: number
    likes: number
    dislikes: number
    satisfaction_rate: number
  }
  funnel: Array<{ key: string; label: string; count: number; rate: number }>
  daily_trend: Array<{
    date: string
    uv: number
    page_views: number
    video_total: number
    image_total: number
    success: number
    downloads: number
    conversions: number
  }>
  template_stats: Array<{
    kind: string
    template: string
    total: number
    success: number
    failed: number
    avg_duration_sec: number
    likes: number
    dislikes: number
  }>
  source_stats: Array<{
    source: string
    uv: number
    page_views: number
    tasks_total: number
    tasks_success: number
    conversions: number
    conversion_rate: number
  }>
  feedback_reasons: Array<{ reason: string; count: number }>
  recent_tasks: Array<{
    id: number
    created_at: number
    kind: string
    mode: string
    template: string
    used_sample: boolean
    source: string
    user_id: number
    claimed_at: number
    status: string
    duration_ms: number
    feedback: string
    feedback_reason: string
    prompt: string
    fail_reason: string
  }>
  available_sources: string[]
}

const TEMPLATE_LABELS: Record<string, string> = {
  day_to_night: '日转夜亮灯（视频）',
  slow_push: '空间缓推（视频）',
  pan_sweep: '平稳横移（视频）',
  ambient_motion: '微风自然（视频）',
  warm_night: '白天变晚上（图片）',
  golden_sunset: '晴天转黄昏（图片）',
  photo_enhance: '光影增强（图片）',
  cream_wood: '奶油原木风（图片）',
  italian_luxury: '意式轻奢风（图片）',
  modern_chinese: '新中式风格（图片）',
  text_prompt: '纯提示词生图',
}

function getRangeBounds(rangeKey: string) {
  const nowSec = Math.floor(Date.now() / 1000)
  if (rangeKey === 'all') return { start: 1, end: nowSec }
  if (rangeKey === 'today') {
    const d = new Date()
    d.setHours(0, 0, 0, 0)
    return { start: Math.floor(d.getTime() / 1000), end: nowSec }
  }
  if (rangeKey === '7d') return { start: nowSec - 7 * 86400, end: nowSec }
  return { start: nowSec - 30 * 86400, end: nowSec }
}

function formatTs(ts: number) {
  if (!ts) return '-'
  const d = new Date(ts * 1000)
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`
}

export function InteriorAnalytics() {
  const [rangeKey, setRangeKey] = useState('30d')
  const [source, setSource] = useState('')
  const [loading, setLoading] = useState(false)
  const [exportingType, setExportingType] = useState('')
  const [data, setData] = useState<InteriorAnalyticsSummary | null>(null)

  const loadSummary = useCallback(async () => {
    setLoading(true)
    try {
      const { start, end } = getRangeBounds(rangeKey)
      const params: Record<string, string | number> = { start, end }
      if (source) params.source = source
      const res = await api.get('/api/admin/interior-analytics/summary', {
        params,
        disableDuplicate: true,
      } as Record<string, unknown>)
      if (res.data?.success) {
        setData(res.data.data as InteriorAnalyticsSummary)
      }
    } finally {
      setLoading(false)
    }
  }, [rangeKey, source])

  useEffect(() => {
    void loadSummary()
  }, [loadSummary])

  const handleExport = async (type: 'tasks' | 'events') => {
    setExportingType(type)
    try {
      const { start, end } = getRangeBounds(rangeKey)
      const params: Record<string, string | number> = { type, start, end }
      if (source) params.source = source
      const res = await api.get('/api/admin/interior-analytics/export', {
        params,
        responseType: 'blob',
        disableDuplicate: true,
        skipBusinessError: true,
      } as Record<string, unknown>)
      const blob = new Blob([res.data], { type: 'text/csv;charset=utf-8;' })
      const url = window.URL.createObjectURL(blob)
      const a = document.createElement('a')
      a.href = url
      a.download = `interior-${type}-${new Date().toISOString().slice(0, 10)}.csv`
      document.body.appendChild(a)
      a.click()
      document.body.removeChild(a)
      window.URL.revokeObjectURL(url)
      toast.success(
        type === 'events' ? '行为日志 CSV 已开始下载' : '任务明细 CSV 已开始下载'
      )
    } catch {
      toast.error('导出 CSV 失败')
    } finally {
      setExportingType('')
    }
  }

  const ov = data?.overview
  const sources = useMemo(
    () => data?.available_sources ?? [],
    [data?.available_sources]
  )

  return (
    <SectionPageLayout>
      <SectionPageLayout.Title>效果图工坊留底分析</SectionPageLayout.Title>
      <SectionPageLayout.Description>
        记录效果图工坊全链路访问漏斗、模板热度、耗时、用户评价与登录转化，支持一键导出原始 CSV
      </SectionPageLayout.Description>
      <SectionPageLayout.Actions>
        <div className='flex flex-wrap items-center gap-2'>
          <select
            value={rangeKey}
            onChange={(e) => setRangeKey(e.target.value)}
            className='h-9 rounded-md border border-input bg-background px-3 text-sm'
          >
            <option value='today'>今天</option>
            <option value='7d'>近 7 天</option>
            <option value='30d'>近 30 天</option>
            <option value='all'>全部历史</option>
          </select>
          <select
            value={source}
            onChange={(e) => setSource(e.target.value)}
            className='h-9 rounded-md border border-input bg-background px-3 text-sm'
          >
            <option value=''>全部来源</option>
            {sources.map((s) => (
              <option key={s} value={s}>
                {s}
              </option>
            ))}
          </select>
          <Button
            variant='outline'
            size='sm'
            disabled={loading}
            onClick={() => void loadSummary()}
          >
            <RefreshCw className='mr-1.5 h-4 w-4' />
            刷新
          </Button>
          <Button
            size='sm'
            disabled={exportingType === 'tasks'}
            onClick={() => void handleExport('tasks')}
          >
            <Download className='mr-1.5 h-4 w-4' />
            导出任务 CSV
          </Button>
          <Button
            variant='outline'
            size='sm'
            disabled={exportingType === 'events'}
            onClick={() => void handleExport('events')}
          >
            <Download className='mr-1.5 h-4 w-4' />
            导出行为 CSV
          </Button>
        </div>
      </SectionPageLayout.Actions>

      <SectionPageLayout.Content>
        <div className='space-y-4'>
          <div className='grid grid-cols-1 gap-3 md:grid-cols-2 lg:grid-cols-3'>
            <Card>
              <CardHeader className='pb-2'>
                <CardTitle className='text-sm text-muted-foreground'>
                  访问人数 (UV) / PV
                </CardTitle>
              </CardHeader>
              <CardContent>
                <div className='text-2xl font-bold'>{ov?.uv ?? 0}</div>
                <p className='text-xs text-muted-foreground'>
                  总访问 PV：{ov?.page_views ?? 0}
                </p>
              </CardContent>
            </Card>
            <Card>
              <CardHeader className='pb-2'>
                <CardTitle className='text-sm text-muted-foreground'>
                  总生成次数 / 成功率
                </CardTitle>
              </CardHeader>
              <CardContent>
                <div className='text-2xl font-bold'>{ov?.tasks_total ?? 0}</div>
                <p className='text-xs text-muted-foreground'>
                  成功 {ov?.tasks_success ?? 0}（{ov?.success_rate ?? 0}%）· 视频{' '}
                  {ov?.video_total ?? 0} / 图片 {ov?.image_total ?? 0}
                </p>
              </CardContent>
            </Card>
            <Card>
              <CardHeader className='pb-2'>
                <CardTitle className='text-sm text-muted-foreground'>
                  真实业务图占比
                </CardTitle>
              </CardHeader>
              <CardContent>
                <div className='text-2xl font-bold'>
                  {ov?.real_image_rate ?? 0}%
                </div>
                <p className='text-xs text-muted-foreground'>
                  真实图 {ov?.real_image_tasks ?? 0} · 示例图{' '}
                  {ov?.sample_tasks ?? 0}
                </p>
              </CardContent>
            </Card>
            <Card>
              <CardHeader className='pb-2'>
                <CardTitle className='text-sm text-muted-foreground'>
                  成品下载 / 图转视频
                </CardTitle>
              </CardHeader>
              <CardContent>
                <div className='text-2xl font-bold'>{ov?.downloads ?? 0}</div>
                <p className='text-xs text-muted-foreground'>
                  下载人数 {ov?.download_users ?? 0} · 图转视频{' '}
                  {ov?.image_to_video_clicks ?? 0} 次
                </p>
              </CardContent>
            </Card>
            <Card>
              <CardHeader className='pb-2'>
                <CardTitle className='text-sm text-muted-foreground'>
                  登录注册转化人数
                </CardTitle>
              </CardHeader>
              <CardContent>
                <div className='text-2xl font-bold'>
                  {ov?.converted_users ?? 0}
                </div>
                <p className='text-xs text-muted-foreground'>
                  触发登录弹窗 {ov?.auth_modal_opens ?? 0} 次
                </p>
              </CardContent>
            </Card>
            <Card>
              <CardHeader className='pb-2'>
                <CardTitle className='text-sm text-muted-foreground'>
                  用户满意度 / 平均耗时
                </CardTitle>
              </CardHeader>
              <CardContent>
                <div className='text-2xl font-bold'>
                  {(ov?.likes ?? 0) + (ov?.dislikes ?? 0) > 0
                    ? `${ov?.satisfaction_rate ?? 0}%`
                    : '暂无评价'}
                </div>
                <p className='text-xs text-muted-foreground'>
                  👍 {ov?.likes ?? 0} / 👎 {ov?.dislikes ?? 0} · 视频均耗{' '}
                  {ov?.avg_video_duration_sec ?? 0}s / 图片{' '}
                  {ov?.avg_image_duration_sec ?? 0}s
                </p>
              </CardContent>
            </Card>
          </div>

          <Card>
            <CardHeader>
              <CardTitle className='text-base'>核心转化漏斗</CardTitle>
            </CardHeader>
            <CardContent className='space-y-3'>
              {(data?.funnel ?? []).map((step) => (
                <div key={step.key} className='space-y-1'>
                  <div className='flex items-center justify-between text-sm'>
                    <span className='font-medium'>{step.label}</span>
                    <span>
                      <strong>{step.count}</strong> 人（{step.rate}%）
                    </span>
                  </div>
                  <Progress value={Math.min(100, Math.round(step.rate || 0))} />
                </div>
              ))}
            </CardContent>
          </Card>

          <div className='grid grid-cols-1 gap-4 lg:grid-cols-12'>
            <Card className='lg:col-span-7'>
              <CardHeader>
                <CardTitle className='text-base'>模板使用与满意度排行</CardTitle>
              </CardHeader>
              <CardContent>
                <Table>
                  <TableHeader>
                    <TableRow>
                      <TableHead>模板</TableHead>
                      <TableHead>提交</TableHead>
                      <TableHead>成功</TableHead>
                      <TableHead>均耗</TableHead>
                      <TableHead>👍/👎</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {(data?.template_stats ?? []).map((row) => (
                      <TableRow key={`${row.kind}_${row.template}`}>
                        <TableCell>
                          <div className='font-medium'>
                            {TEMPLATE_LABELS[row.template] || row.template}
                          </div>
                          <div className='text-xs text-muted-foreground'>
                            {row.kind === 'image' ? '图片' : '视频'} ·{' '}
                            {row.template}
                          </div>
                        </TableCell>
                        <TableCell>{row.total}</TableCell>
                        <TableCell>{row.success}</TableCell>
                        <TableCell>
                          {row.avg_duration_sec > 0
                            ? `${row.avg_duration_sec}s`
                            : '-'}
                        </TableCell>
                        <TableCell>
                          {row.likes} / {row.dislikes}
                        </TableCell>
                      </TableRow>
                    ))}
                  </TableBody>
                </Table>
              </CardContent>
            </Card>

            <div className='space-y-4 lg:col-span-5'>
              <Card>
                <CardHeader>
                  <CardTitle className='text-base'>来源渠道转化对比</CardTitle>
                </CardHeader>
                <CardContent>
                  <Table>
                    <TableHeader>
                      <TableRow>
                        <TableHead>来源</TableHead>
                        <TableHead>UV</TableHead>
                        <TableHead>生成</TableHead>
                        <TableHead>转化</TableHead>
                      </TableRow>
                    </TableHeader>
                    <TableBody>
                      {(data?.source_stats ?? []).map((row) => (
                        <TableRow key={row.source}>
                          <TableCell>{row.source}</TableCell>
                          <TableCell>{row.uv}</TableCell>
                          <TableCell>{row.tasks_total}</TableCell>
                          <TableCell>
                            {row.conversions} ({row.conversion_rate}%)
                          </TableCell>
                        </TableRow>
                      ))}
                    </TableBody>
                  </Table>
                </CardContent>
              </Card>

              <Card>
                <CardHeader>
                  <CardTitle className='text-base'>不满意原因分布</CardTitle>
                </CardHeader>
                <CardContent className='space-y-2'>
                  {(data?.feedback_reasons ?? []).length === 0 ? (
                    <div className='text-sm text-muted-foreground'>
                      暂无差评反馈
                    </div>
                  ) : (
                    (data?.feedback_reasons ?? []).map((item) => (
                      <div
                        key={item.reason}
                        className='flex items-center justify-between text-sm'
                      >
                        <span>{item.reason}</span>
                        <Badge variant='secondary'>{item.count} 次</Badge>
                      </div>
                    ))
                  )}
                </CardContent>
              </Card>
            </div>
          </div>

          <Card>
            <CardHeader>
              <CardTitle className='text-base'>最近 50 条留底任务明细</CardTitle>
            </CardHeader>
            <CardContent className='overflow-x-auto'>
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>时间</TableHead>
                    <TableHead>类型/模式</TableHead>
                    <TableHead>模板</TableHead>
                    <TableHead>素材</TableHead>
                    <TableHead>来源/身份</TableHead>
                    <TableHead>状态/耗时</TableHead>
                    <TableHead>评价</TableHead>
                    <TableHead>提示词</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {(data?.recent_tasks ?? []).map((row) => (
                    <TableRow key={row.id}>
                      <TableCell className='whitespace-nowrap text-xs'>
                        {formatTs(row.created_at)}
                      </TableCell>
                      <TableCell className='whitespace-nowrap'>
                        <Badge variant='outline'>
                          {row.kind === 'image' ? '图片' : '视频'}
                          {row.mode ? ` · ${row.mode}` : ''}
                        </Badge>
                      </TableCell>
                      <TableCell className='whitespace-nowrap text-xs'>
                        {TEMPLATE_LABELS[row.template] || row.template || '-'}
                      </TableCell>
                      <TableCell className='whitespace-nowrap'>
                        <Badge variant={row.used_sample ? 'secondary' : 'default'}>
                          {row.used_sample ? '示例图' : '真实图'}
                        </Badge>
                      </TableCell>
                      <TableCell className='whitespace-nowrap text-xs'>
                        {row.source || 'direct'} ·{' '}
                        {row.user_id > 0 ? `#${row.user_id}` : '游客'}
                      </TableCell>
                      <TableCell className='whitespace-nowrap text-xs'>
                        {row.status}
                        {row.duration_ms > 0
                          ? ` (${(row.duration_ms / 1000).toFixed(1)}s)`
                          : ''}
                      </TableCell>
                      <TableCell className='whitespace-nowrap text-xs'>
                        {row.feedback === 'like'
                          ? '满意'
                          : row.feedback === 'dislike'
                            ? `需改进${row.feedback_reason ? `: ${row.feedback_reason}` : ''}`
                            : '-'}
                      </TableCell>
                      <TableCell className='max-w-[260px] truncate text-xs'>
                        {row.fail_reason || row.prompt || '-'}
                      </TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            </CardContent>
          </Card>
        </div>
      </SectionPageLayout.Content>
    </SectionPageLayout>
  )
}
