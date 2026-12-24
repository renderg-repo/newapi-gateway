/*
Copyright (C) 2025 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.
*/

import React, { useCallback, useEffect, useMemo, useState } from 'react';
import {
  Button,
  Card,
  Empty,
  Progress,
  Select,
  Spin,
  Table,
  Tag,
  Typography,
} from '@douyinfe/semi-ui';
import {
  IconDownload,
  IconRefresh,
} from '@douyinfe/semi-icons';
import { API, showError, showSuccess } from '../../helpers';

const { Title, Text } = Typography;

const RANGE_OPTIONS = [
  { label: '今天', value: 'today' },
  { label: '近 7 天', value: '7d' },
  { label: '近 30 天', value: '30d' },
  { label: '全部历史', value: 'all' },
];

const TEMPLATE_LABELS = {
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
};

function getRangeBounds(rangeKey) {
  const nowSec = Math.floor(Date.now() / 1000);
  if (rangeKey === 'all') {
    return { start: 1, end: nowSec };
  }
  if (rangeKey === 'today') {
    const d = new Date();
    d.setHours(0, 0, 0, 0);
    return { start: Math.floor(d.getTime() / 1000), end: nowSec };
  }
  if (rangeKey === '7d') {
    return { start: nowSec - 7 * 86400, end: nowSec };
  }
  return { start: nowSec - 30 * 86400, end: nowSec };
}

function formatTs(ts) {
  if (!ts) return '-';
  const d = new Date(ts * 1000);
  const pad = (n) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`;
}

const InteriorAnalytics = () => {
  const [rangeKey, setRangeKey] = useState('30d');
  const [source, setSource] = useState('');
  const [loading, setLoading] = useState(false);
  const [exportingType, setExportingType] = useState('');
  const [data, setData] = useState(null);

  const loadSummary = useCallback(async () => {
    setLoading(true);
    try {
      const { start, end } = getRangeBounds(rangeKey);
      const params = { start, end };
      if (source) params.source = source;
      const res = await API.get('/api/admin/interior-analytics/summary', {
        params,
        disableDuplicate: true,
      });
      if (res.data?.success) {
        setData(res.data.data);
      } else {
        showError(res.data?.message || '加载效果图分析数据失败');
      }
    } catch (err) {
      showError(err?.message || '加载效果图分析数据失败');
    } finally {
      setLoading(false);
    }
  }, [rangeKey, source]);

  useEffect(() => {
    loadSummary();
  }, [loadSummary]);

  const handleExport = async (type) => {
    setExportingType(type);
    try {
      const { start, end } = getRangeBounds(rangeKey);
      const params = { type, start, end };
      if (source) params.source = source;
      const res = await API.get('/api/admin/interior-analytics/export', {
        params,
        responseType: 'blob',
        disableDuplicate: true,
      });
      const blob = new Blob([res.data], { type: 'text/csv;charset=utf-8;' });
      const url = window.URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      const stamp = new Date().toISOString().slice(0, 10);
      a.download = `interior-${type}-${stamp}.csv`;
      document.body.appendChild(a);
      a.click();
      document.body.removeChild(a);
      window.URL.revokeObjectURL(url);
      showSuccess(type === 'events' ? '行为日志 CSV 已开始下载' : '任务明细 CSV 已开始下载');
    } catch (err) {
      showError(err?.message || '导出 CSV 失败');
    } finally {
      setExportingType('');
    }
  };

  const overview = data?.overview || {};
  const funnel = data?.funnel || [];
  const dailyTrend = data?.daily_trend || [];
  const templateStats = data?.template_stats || [];
  const sourceStats = data?.source_stats || [];
  const feedbackReasons = data?.feedback_reasons || [];
  const recentTasks = data?.recent_tasks || [];

  const sourceOptions = useMemo(() => {
    const base = [{ label: '全部来源', value: '' }];
    const list = data?.available_sources || [];
    list.forEach((s) => base.push({ label: s, value: s }));
    return base;
  }, [data?.available_sources]);

  const templateColumns = [
    {
      title: '模板',
      dataIndex: 'template',
      render: (val, row) => (
        <div>
          <div className='font-medium'>{TEMPLATE_LABELS[val] || val}</div>
          <Text type='tertiary' size='small'>
            {row.kind === 'image' ? '图片' : '视频'} · {val}
          </Text>
        </div>
      ),
    },
    { title: '提交次数', dataIndex: 'total', width: 90 },
    { title: '成功', dataIndex: 'success', width: 75 },
    { title: '失败', dataIndex: 'failed', width: 75 },
    {
      title: '平均耗时',
      dataIndex: 'avg_duration_sec',
      width: 95,
      render: (v) => (v > 0 ? `${v}s` : '-'),
    },
    {
      title: '评价 👍 / 👎',
      key: 'fb',
      width: 115,
      render: (_, row) => (
        <span>
          <Tag color='green' size='small' className='mr-1'>
            {row.likes || 0}
          </Tag>
          <Tag color='amber' size='small'>
            {row.dislikes || 0}
          </Tag>
        </span>
      ),
    },
  ];

  const sourceColumns = [
    { title: '来源标识', dataIndex: 'source' },
    { title: '访问 UV', dataIndex: 'uv', width: 85 },
    { title: 'PV', dataIndex: 'page_views', width: 70 },
    { title: '生成数', dataIndex: 'tasks_total', width: 80 },
    { title: '成功数', dataIndex: 'tasks_success', width: 80 },
    {
      title: '登录转化',
      key: 'conv',
      width: 115,
      render: (_, row) => `${row.conversions || 0} (${row.conversion_rate || 0}%)`,
    },
  ];

  const dailyColumns = [
    { title: '日期', dataIndex: 'date', width: 115 },
    { title: '访问 UV', dataIndex: 'uv', width: 85 },
    { title: '访问 PV', dataIndex: 'page_views', width: 85 },
    { title: '视频提交', dataIndex: 'video_total', width: 90 },
    { title: '图片提交', dataIndex: 'image_total', width: 90 },
    { title: '成功出片', dataIndex: 'success', width: 90 },
    { title: '下载次数', dataIndex: 'downloads', width: 90 },
    { title: '登录转化', dataIndex: 'conversions', width: 90 },
  ];

  const recentColumns = [
    {
      title: '时间',
      dataIndex: 'created_at',
      width: 155,
      render: (v) => formatTs(v),
    },
    {
      title: '类型 / 模式',
      key: 'kind_mode',
      width: 120,
      render: (_, row) => (
        <Tag color={row.kind === 'image' ? 'blue' : 'purple'} size='small'>
          {row.kind === 'image' ? '图片' : '视频'}
          {row.mode ? ` · ${row.mode}` : ''}
        </Tag>
      ),
    },
    {
      title: '模板',
      dataIndex: 'template',
      width: 145,
      render: (v) => TEMPLATE_LABELS[v] || v || '-',
    },
    {
      title: '素材',
      dataIndex: 'used_sample',
      width: 85,
      render: (v) => (
        <Tag color={v ? 'grey' : 'cyan'} size='small'>
          {v ? '示例图' : '真实图'}
        </Tag>
      ),
    },
    {
      title: '来源 / 身份',
      key: 'identity',
      width: 140,
      render: (_, row) => (
        <div>
          <Text size='small'>{row.source || 'direct'}</Text>
          <div>
            <Text type='tertiary' size='small'>
              {row.user_id > 0 ? `用户#${row.user_id}` : '游客'}
              {row.claimed_at > 0 ? ' (已转化)' : ''}
            </Text>
          </div>
        </div>
      ),
    },
    {
      title: '状态 / 耗时',
      key: 'status_dur',
      width: 120,
      render: (_, row) => (
        <div>
          <Tag
            size='small'
            color={
              row.status === 'completed'
                ? 'green'
                : row.status === 'failed'
                  ? 'red'
                  : 'blue'
            }
          >
            {row.status}
          </Tag>
          {row.duration_ms > 0 && (
            <Text type='tertiary' size='small' className='ml-1'>
              {(row.duration_ms / 1000).toFixed(1)}s
            </Text>
          )}
        </div>
      ),
    },
    {
      title: '评价',
      key: 'feedback',
      width: 140,
      render: (_, row) =>
        row.feedback === 'like' ? (
          <Tag color='green' size='small'>
            满意
          </Tag>
        ) : row.feedback === 'dislike' ? (
          <Tag color='amber' size='small'>
            需改进{row.feedback_reason ? `：${row.feedback_reason}` : ''}
          </Tag>
        ) : (
          <Text type='tertiary' size='small'>
            -
          </Text>
        ),
    },
    {
      title: '提示词 / 失败原因',
      key: 'prompt',
      render: (_, row) => (
        <div className='max-w-[320px] truncate' title={row.fail_reason || row.prompt}>
          {row.fail_reason ? (
            <Text type='danger' size='small'>
              {row.fail_reason}
            </Text>
          ) : (
            <Text size='small'>{row.prompt || '-'}</Text>
          )}
        </div>
      ),
    },
  ];

  const statCards = [
    {
      title: '访问人数 (UV) / PV',
      value: `${overview.uv || 0}`,
      sub: `总访问 PV：${overview.page_views || 0}`,
    },
    {
      title: '总生成次数 / 成功率',
      value: `${overview.tasks_total || 0}`,
      sub: `成功 ${overview.tasks_success || 0}（${overview.success_rate || 0}%）· 视频 ${overview.video_total || 0} / 图片 ${overview.image_total || 0}`,
    },
    {
      title: '真实业务图占比',
      value: `${overview.real_image_rate || 0}%`,
      sub: `真实图 ${overview.real_image_tasks || 0} · 示例图 ${overview.sample_tasks || 0}`,
    },
    {
      title: '成品下载 / 图转视频',
      value: `${overview.downloads || 0}`,
      sub: `下载人数 ${overview.download_users || 0} · 图转视频 ${overview.image_to_video_clicks || 0} 次`,
    },
    {
      title: '登录注册转化人数',
      value: `${overview.converted_users || 0}`,
      sub: `触发登录弹窗 ${overview.auth_modal_opens || 0} 次`,
    },
    {
      title: '用户满意度 / 平均耗时',
      value:
        (overview.likes || 0) + (overview.dislikes || 0) > 0
          ? `${overview.satisfaction_rate || 0}%`
          : '暂无评价',
      sub: `👍 ${overview.likes || 0} / 👎 ${overview.dislikes || 0} · 视频均耗 ${overview.avg_video_duration_sec || 0}s / 图片 ${overview.avg_image_duration_sec || 0}s`,
    },
  ];

  return (
    <div className='mt-[60px] px-3 pb-8'>
      <div className='mb-4 flex flex-wrap items-center justify-between gap-3'>
        <div>
          <Title heading={4} style={{ margin: 0 }}>
            效果图工坊留底分析
          </Title>
          <Text type='tertiary' size='small'>
            全链路留底记录（访问漏斗、真实图占比、模板热度、耗时、用户评价与登录转化），支持一键导出原始 CSV
          </Text>
        </div>
        <div className='flex flex-wrap items-center gap-2'>
          <Select
            value={rangeKey}
            onChange={(v) => setRangeKey(v)}
            optionList={RANGE_OPTIONS}
            style={{ width: 120 }}
          />
          <Select
            value={source}
            onChange={(v) => setSource(v)}
            optionList={sourceOptions}
            style={{ width: 150 }}
            placeholder='筛选来源'
          />
          <Button
            icon={<IconRefresh />}
            loading={loading}
            onClick={loadSummary}
          >
            刷新
          </Button>
          <Button
            theme='solid'
            type='primary'
            icon={<IconDownload />}
            loading={exportingType === 'tasks'}
            onClick={() => handleExport('tasks')}
          >
            导出任务明细 CSV
          </Button>
          <Button
            icon={<IconDownload />}
            loading={exportingType === 'events'}
            onClick={() => handleExport('events')}
          >
            导出行为日志 CSV
          </Button>
        </div>
      </div>

      <Spin spinning={loading}>
        <div className='mb-4 grid grid-cols-1 gap-3 md:grid-cols-2 lg:grid-cols-3'>
          {statCards.map((item) => (
            <Card key={item.title} bodyStyle={{ padding: '14px 16px' }}>
              <Text type='tertiary' size='small'>
                {item.title}
              </Text>
              <div className='my-1 text-2xl font-bold'>{item.value}</div>
              <Text type='tertiary' size='small'>
                {item.sub}
              </Text>
            </Card>
          ))}
        </div>

        <Card title='核心转化漏斗' className='mb-4'>
          {funnel.length === 0 ? (
            <Empty description='暂无数据' />
          ) : (
            <div className='space-y-3'>
              {funnel.map((step) => (
                <div key={step.key}>
                  <div className='mb-1 flex items-center justify-between text-sm'>
                    <span className='font-medium'>{step.label}</span>
                    <span>
                      <strong>{step.count}</strong> 人（占访问 UV {step.rate}%）
                    </span>
                  </div>
                  <Progress
                    percent={Math.min(100, Math.round(step.rate || 0))}
                    showInfo={false}
                    stroke='var(--semi-color-primary)'
                  />
                </div>
              ))}
            </div>
          )}
        </Card>

        <div className='mb-4 grid grid-cols-1 gap-4 lg:grid-cols-12'>
          <div className='lg:col-span-7'>
            <Card title='模板使用与满意度排行'>
              <Table
                columns={templateColumns}
                dataSource={templateStats}
                rowKey={(r) => `${r.kind}_${r.template}`}
                pagination={false}
                size='small'
                empty={<Empty description='暂无生成记录' />}
              />
            </Card>
          </div>

          <div className='space-y-4 lg:col-span-5'>
            <Card title='来源渠道转化对比'>
              <Table
                columns={sourceColumns}
                dataSource={sourceStats}
                rowKey='source'
                pagination={false}
                size='small'
                empty={<Empty description='暂无来源数据' />}
              />
            </Card>

            <Card title='不满意原因分布'>
              {feedbackReasons.length === 0 ? (
                <Empty description='暂无差评反馈' />
              ) : (
                <div className='space-y-2'>
                  {feedbackReasons.map((item) => (
                    <div
                      key={item.reason}
                      className='flex items-center justify-between text-sm'
                    >
                      <span>{item.reason}</span>
                      <Tag color='amber'>{item.count} 次</Tag>
                    </div>
                  ))}
                </div>
              )}
            </Card>
          </div>
        </div>

        <Card title='每日使用趋势' className='mb-4'>
          <Table
            columns={dailyColumns}
            dataSource={dailyTrend}
            rowKey='date'
            pagination={{ pageSize: 10 }}
            size='small'
            empty={<Empty description='暂无每日趋势数据' />}
          />
        </Card>

        <Card title='最近 50 条留底任务明细'>
          <Table
            columns={recentColumns}
            dataSource={recentTasks}
            rowKey='id'
            pagination={{ pageSize: 10 }}
            size='small'
            scroll={{ x: 1080 }}
            empty={<Empty description='暂无任务留底数据' />}
          />
        </Card>
      </Spin>
    </div>
  );
};

export default InteriorAnalytics;
