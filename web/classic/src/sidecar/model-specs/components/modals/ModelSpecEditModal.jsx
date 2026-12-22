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

For commercial licensing, please contact support@quantumnous.com
*/

import React, { useState, useEffect, useRef, useMemo, useCallback } from 'react';
import {
  SideSheet,
  Form,
  Input,
  Switch,
  Typography,
  Button,
  Space,
  Spin,
  Tag,
} from '@douyinfe/semi-ui';
import { IconSearch, IconLock, IconPlus, IconUser } from '@douyinfe/semi-icons';
import { Save, X } from 'lucide-react';
import {
  CAPABILITY_OPTIONS,
  parseCapabilities,
  parseAllowedUserIDs,
} from '../../utils';
import { API } from '../../../../helpers';

const { Title } = Typography;

// 模拟翻译函数
const defaultT = (key) => {
  const translations = {
    '编辑模型规格': '编辑模型规格',
    '创建模型规格': '创建模型规格',
    '基本信息': '基本信息',
    '模型名称': '模型名称',
    '请选择模型': '请选择模型',
    '规格信息': '规格信息',
    '上下文长度': '上下文长度',
    '最大输出 Tokens': '最大输出 Tokens',
    '能力配置': '能力配置',
    '元数据': '元数据',
    '发布日期': '发布日期',
    '知识截止': '知识截止',
    '参数量': '参数量',
    '状态': '状态',
    '启用': '启用',
    '禁用': '禁用',
    '启用或禁用该模型规格': '启用或禁用该模型规格',
    '确认': '确认',
    '取消': '取消',
  };
  return translations[key] || key;
};

const ModelSpecEditModal = ({
  visible,
  editingSpec,
  onCancel,
  onOk,
  loading,
  t: propT,
}) => {
  const t = propT || defaultT;
  const formApiRef = useRef(null);
  const isEdit = editingSpec && editingSpec.id !== undefined;
  const placement = useMemo(() => (isEdit ? 'right' : 'right'), [isEdit]);
  const [capCount, setCapCount] = useState(
    editingSpec?.capabilities ? parseCapabilities(editingSpec.capabilities).length : 0
  );
  const [modelOptions, setModelOptions] = useState([]);
  const [isPrivate, setIsPrivate] = useState(false);
  const [allowedUsers, setAllowedUsers] = useState([]);
  const [userKeyword, setUserKeyword] = useState('');
  const [userPage, setUserPage] = useState(1);
  const [searchFailed, setSearchFailed] = useState(false);
  const [moreUsers, setMoreUsers] = useState(false);
  const [searchVersion, setSearchVersion] = useState(0);
  const [searchingUsers, setSearchingUsers] = useState(false);
  const [searchResults, setSearchResults] = useState([]);
  const capabilityOptions = useMemo(
    () =>
      CAPABILITY_OPTIONS.map((option) => ({
        ...option,
        label: t(option.label),
      })),
    [t]
  );

  const buildInitialAllowedUsers = useCallback((spec) => {
    const users = Array.isArray(spec?.allowed_users) ? spec.allowed_users : [];
    const map = new Map();
    users.forEach((u) => {
      if (u && u.id) {
        map.set(Number(u.id), {
          id: Number(u.id),
          username: u.username || '',
          display_name: u.display_name || '',
          email: u.email || '',
        });
      }
    });
    parseAllowedUserIDs(spec?.allowed_user_ids).forEach((id) => {
      if (!map.has(id)) {
        map.set(id, { id, username: `UID #${id}`, display_name: '', email: '' });
      }
    });
    return Array.from(map.values());
  }, []);

  // 弹窗打开时加载所有已启用渠道模型（含隐藏/新接入模型），失败时降级公开目录
  useEffect(() => {
    if (!visible) return;
    let cancelled = false;
    const applyNames = (rawNames) => {
      if (cancelled) return;
      const merged = new Set(rawNames.filter((n) => typeof n === 'string' && n.trim()));
      if (editingSpec?.model_name) {
        merged.add(editingSpec.model_name);
      }
      const sorted = [...merged].sort();
      setModelOptions(sorted.map((n) => ({ value: n, label: n })));
    };
    API.get('/api/channel/models_enabled')
      .then((res) => {
        if (res.data?.success && Array.isArray(res.data.data)) {
          applyNames(res.data.data);
          return;
        }
        return API.get('/api/model-catalog').then((fallback) => {
          if (fallback.data?.success && Array.isArray(fallback.data.data)) {
            applyNames(fallback.data.data.map((m) => m.model_name));
          }
        });
      })
      .catch(() => {
        API.get('/api/model-catalog')
          .then((fallback) => {
            if (fallback.data?.success && Array.isArray(fallback.data.data)) {
              applyNames(fallback.data.data.map((m) => m.model_name));
            }
          })
          .catch(() => {});
      });
    return () => {
      cancelled = true;
    };
  }, [visible, editingSpec?.model_name]);

  const getInitValues = () => ({
    model_name: editingSpec?.model_name || '',
    context_length: editingSpec?.context_length ?? 0,
    max_output_tokens: editingSpec?.max_output_tokens ?? 0,
    capabilities: editingSpec?.capabilities ? parseCapabilities(editingSpec.capabilities) : [],
    release_date: editingSpec?.release_date || '',
    knowledge_cutoff: editingSpec?.knowledge_cutoff || '',
    parameter_count: editingSpec?.parameter_count || '',
    status: editingSpec ? editingSpec.status === 1 : true,
  });

  useEffect(() => {
    if (visible) {
      if (formApiRef.current) {
        formApiRef.current.setValues(getInitValues());
      }
      const caps = editingSpec?.capabilities ? parseCapabilities(editingSpec.capabilities) : [];
      setCapCount(caps.length);
      setIsPrivate(editingSpec?.visibility === 'private');
      setAllowedUsers(buildInitialAllowedUsers(editingSpec));
      setUserKeyword('');
      setUserPage(1);
      setSearchResults([]);
    }
  }, [visible, editingSpec?.id, buildInitialAllowedUsers]);

  // 搜索白名单用户（防抖）
  useEffect(() => {
    if (!visible || !isPrivate) return;
    const kw = userKeyword.trim();
    setSearchResults([]);
    setMoreUsers(false);
    setSearchFailed(false);
    if (!kw) {
      setSearchResults([]);
      setSearchingUsers(false);
      return;
    }
    let cancelled = false;
    setSearchingUsers(true);
    const timer = setTimeout(async () => {
      try {
        const res = await API.get('/api/user/search', {
          params: { keyword: kw, p: userPage, page_size: 20 },
        });
        const items = res.data?.data?.items ?? res.data?.data ?? [];
        if (res.data?.success === false || !Array.isArray(items)) throw new Error('search');
        if (!cancelled) {
          setMoreUsers(Number(res.data?.data?.total) > userPage * 20);
          setSearchResults(
            items.map((u) => ({
              id: Number(u.id),
              username: String(u.username || ''),
              display_name: u.display_name ? String(u.display_name) : '',
              email: u.email ? String(u.email) : '',
            }))
          );
        }
      } catch {
        if (!cancelled) {
          setSearchFailed(true);
          setSearchResults([]);
        }
      } finally {
        if (!cancelled) {
          setSearchingUsers(false);
        }
      }
    }, 300);

    return () => {
      cancelled = true;
      clearTimeout(timer);
    };
  }, [visible, isPrivate, userKeyword, userPage, searchVersion]);

  const handleAddWhitelistUser = (user) => {
    setAllowedUsers((prev) => {
      if (prev.some((u) => u.id === user.id)) return prev;
      return [...prev, user];
    });
  };

  const handleRemoveWhitelistUser = (userId) => {
    setAllowedUsers((prev) => prev.filter((u) => u.id !== userId));
  };

  const handleSubmit = async (values) => {
    const submitData = {
      ...values,
      id: isEdit ? editingSpec.id : undefined,
      // 编辑模式下 model_name 字段 disabled，表单不会提交该值，需手动补上
      model_name: isEdit ? editingSpec.model_name : values.model_name,
      // 后端 ShouldBindJSON 期望 []string，直接传数组
      capabilities: values.capabilities || [],
      // 后端字段为 int，空字符串会导致 JSON 解析失败
      context_length: Number(values.context_length) || 0,
      max_output_tokens: Number(values.max_output_tokens) || 0,
      visibility: isPrivate ? 'private' : 'public',
      allowed_user_ids: allowedUsers.map((u) => u.id),
      status: values.status ? 1 : 0,
    };
    onOk(submitData, isEdit);
  };

  const getFormApi = (api) => {
    formApiRef.current = api;
    if (api && api.watch) {
      api.watch((field, value) => {
        if (field === 'capabilities') {
          if (value.length > 5) {
            api.setValue('capabilities', value.slice(0, 5));
            setCapCount(5);
          } else {
            setCapCount(value.length);
          }
        }
      });
    }
  };

  return (
    <SideSheet
      placement={placement}
      title={
        <Space>
          {isEdit ? (
            <Tag color='blue' shape='circle'>
              {t('更新')}
            </Tag>
          ) : (
            <Tag color='green' shape='circle'>
              {t('新建')}
            </Tag>
          )}
          <Title heading={4} className='m-0'>
            {isEdit ? t('编辑模型规格') : t('创建模型规格')}
          </Title>
        </Space>
      }
      bodyStyle={{ padding: '0' }}
      visible={visible}
      width={600}
      footer={
        <div className='flex justify-end'>
          <Space>
            <Button
              theme='solid'
              className='!rounded-lg'
              onClick={() => formApiRef.current?.submitForm()}
              icon={<Save size={16} />}
              loading={loading}
            >
              {t('确认')}
            </Button>
            <Button
              theme='light'
              className='!rounded-lg'
              type='primary'
              onClick={onCancel}
              icon={<X size={16} />}
            >
              {t('取消')}
            </Button>
          </Space>
        </div>
      }
      closeIcon={null}
      onCancel={onCancel}
    >
      <Spin spinning={loading}>
        <Form
          key={isEdit ? `edit-${editingSpec.id}` : 'new'}
          initValues={getInitValues()}
          getFormApi={getFormApi}
          onSubmit={handleSubmit}
          className='p-4'
        >
          <div className='space-y-6'>
            {/* 基本信息 */}
            <div className='space-y-4'>
              <Title heading={6} className='mb-0'>{t('基本信息')}</Title>

              <Form.Select
                field='model_name'
                label={t('模型名称')}
                placeholder={t('请选择或输入模型')}
                disabled={isEdit}
                filter
                allowCreate
                showSearchClear
                style={{ width: '100%' }}
                optionList={modelOptions}
                rules={[{ required: true, message: t('请选择模型') }]}
              />
            </div>

            {/* 规格信息 */}
            <div className='space-y-4'>
              <Title heading={6} className='mb-0'>{t('规格信息')}</Title>

              <div className='grid grid-cols-2 gap-4'>
                <Form.InputNumber
                  field='context_length'
                  label={t('上下文长度')}
                  placeholder='128000'
                  style={{ width: '100%' }}
                />

                <Form.InputNumber
                  field='max_output_tokens'
                  label={t('最大输出 Tokens')}
                  placeholder='16384'
                  style={{ width: '100%' }}
                />
              </div>

              <div className='grid grid-cols-2 gap-4'>
                <Form.Input
                  field='parameter_count'
                  label={t('参数量')}
                  placeholder='1.76T'
                  style={{ width: '100%' }}
                />

                <Form.Input
                  field='knowledge_cutoff'
                  label={t('知识截止')}
                  placeholder='2026-05'
                  style={{ width: '100%' }}
                />
              </div>

              <Form.CheckboxGroup
                field='capabilities'
                label={t('能力配置')}
                labelExtra={<span className='text-xs text-gray-400'>（{capCount}/5）</span>}
                direction='horizontal'
                style={{ display: 'grid', gridTemplateColumns: 'repeat(3, 1fr)', gap: 8 }}
                options={capabilityOptions}
              />
            </div>

            {/* 元数据 */}
            <div className='space-y-4'>
              <Title heading={6} className='mb-0'>{t('元数据')}</Title>

              <div className='grid grid-cols-1 gap-4'>
                <Form.Input
                  field='release_date'
                  label={t('发布日期')}
                  placeholder='2024-01'
                />
              </div>

              <div
                className='flex items-center justify-between rounded-lg p-4'
                style={{ border: '1px solid var(--semi-color-border)' }}
              >
                <div className='space-y-0.5'>
                  <Typography.Text strong>{t('状态')}</Typography.Text>
                  <div>
                    <Typography.Text type='tertiary' size='small'>
                      {t('启用或禁用该模型规格')}
                    </Typography.Text>
                  </div>
                </div>
                <Form.Switch field='status' noLabel />
              </div>
            </div>

            {/* 访问权限与白名单 */}
            <div className='space-y-4'>
              <Title heading={6} className='mb-0'>
                访问权限（隐藏与白名单）
              </Title>

              <div
                className='flex items-center justify-between rounded-lg p-4'
                style={{ border: '1px solid var(--semi-color-border)' }}
              >
                <div className='space-y-0.5 pr-4'>
                  <div className='flex items-center gap-1.5'>
                    <IconLock size='small' />
                    <Typography.Text strong>
                      隐藏模型（仅白名单账号可用）
                    </Typography.Text>
                  </div>
                  <div>
                    <Typography.Text type='tertiary' size='small'>
                      开启后官网模型广场与未授权账号的模型列表将隐藏此模型，未授权调用直接返回 403；管理员账号默认可用。
                    </Typography.Text>
                  </div>
                </div>
                <Switch checked={isPrivate} onChange={setIsPrivate} />
              </div>

              {isPrivate && (
                <div
                  className='rounded-lg p-4 space-y-3'
                  style={{
                    border: '1px solid var(--semi-color-border)',
                    backgroundColor: 'var(--semi-color-fill-0)',
                  }}
                >
                  <div className='flex items-center justify-between'>
                    <Typography.Text strong size='small'>
                      白名单授权账号（已添加 {allowedUsers.length} 人）
                    </Typography.Text>
                    {allowedUsers.length > 0 && (
                      <Button
                        htmlType='button'
                        size='small'
                        type='danger'
                        theme='borderless'
                        onClick={() => setAllowedUsers([])}
                      >
                        清空全部
                      </Button>
                    )}
                  </div>

                  {allowedUsers.length > 0 ? (
                    <div className='flex flex-wrap gap-2'>
                      {allowedUsers.map((u) => (
                        <Tag
                          key={u.id}
                          color='orange'
                          size='large'
                          closable
                          onClose={() => handleRemoveWhitelistUser(u.id)}
                          prefixIcon={<IconUser size='extra-small' />}
                        >
                          {u.username || u.display_name || `UID #${u.id}`}
                          {u.display_name && u.display_name !== u.username
                            ? ` (${u.display_name})`
                            : ''}
                          {` · #${u.id}`}
                        </Tag>
                      ))}
                    </div>
                  ) : (
                    <Typography.Text type='tertiary' size='small'>
                      暂未添加普通账号（当前仅管理员账号可调用此模型）
                    </Typography.Text>
                  )}

                  <Input
                    value={userKeyword}
                    onChange={(value) => { setUserPage(1); setUserKeyword(value); }}
                    prefix={<IconSearch />}
                    placeholder='输入用户名 / 手机号 / 昵称 / 邮箱 / ID 搜索添加...'
                    showClear
                  />

                  {userKeyword.trim() !== '' && (
                    <div
                      className='rounded-md max-h-48 overflow-y-auto'
                      style={{
                        border: '1px solid var(--semi-color-border)',
                        backgroundColor: 'var(--semi-color-bg-2)',
                      }}
                    >
                      {searchingUsers ? (
                        <div className='p-3 text-center'>
                          <Spin size='small' />
                        </div>
                      ) : searchFailed ? (
                        <div role='alert' className='p-3 text-center'>
                          {t('搜索失败')}
                          <Button htmlType='button' theme='borderless' onClick={() => setSearchVersion((v) => v + 1)}>
                            {t('重试')}
                          </Button>
                        </div>
                      ) : searchResults.length === 0 ? (
                        <div className='p-3 text-center'>
                          <Typography.Text type='tertiary' size='small'>
                            未找到匹配账号
                          </Typography.Text>
                        </div>
                      ) : (
                        searchResults.map((user) => {
                          const added = allowedUsers.some((u) => u.id === user.id);
                          return (
                            <div
                              key={user.id}
                              className='flex items-center justify-between px-3 py-2'
                              style={{
                                borderBottom: '1px solid var(--semi-color-border)',
                              }}
                            >
                              <div className='min-w-0 pr-2'>
                                <div className='flex items-center gap-2'>
                                  <Typography.Text strong size='small'>
                                    {user.username || `UID #${user.id}`}
                                  </Typography.Text>
                                  <Tag size='small' color='grey'>
                                    ID: {user.id}
                                  </Tag>
                                </div>
                                {(user.display_name && user.display_name !== user.username) ||
                                user.email ? (
                                  <div>
                                    <Typography.Text type='tertiary' size='small'>
                                      {[
                                        user.display_name &&
                                        user.display_name !== user.username
                                          ? user.display_name
                                          : null,
                                        user.email || null,
                                      ]
                                        .filter(Boolean)
                                        .join(' · ')}
                                    </Typography.Text>
                                  </div>
                                ) : null}
                              </div>
                              {added ? (
                                <Tag color='green' size='small'>
                                  已添加
                                </Tag>
                              ) : (
                                <Button
                                  htmlType='button'
                                  size='small'
                                  type='primary'
                                  theme='light'
                                  icon={<IconPlus />}
                                  onClick={() => handleAddWhitelistUser(user)}
                                >
                                  添加
                                </Button>
                              )}
                            </div>
                          );
                        })
                      )}
                      {!searchingUsers && !searchFailed && (moreUsers || userPage > 1) && (
                        <div className='flex items-center justify-center gap-2 p-2'>
                          <Button htmlType='button' disabled={userPage === 1} onClick={() => setUserPage((v) => v - 1)}>{t('上一页')}</Button>
                          {userPage}
                          <Button htmlType='button' disabled={!moreUsers} onClick={() => setUserPage((v) => v + 1)}>{t('下一页')}</Button>
                        </div>
                      )}
                    </div>
                  )}
                </div>
              )}
            </div>
          </div>
        </Form>
      </Spin>
    </SideSheet>
  );
};

export default ModelSpecEditModal;
