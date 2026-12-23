import { useState, useEffect, useRef, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { API as api } from '../../helpers';
import './marketing.css';

type Config = {
  revision: number;
  enabled: boolean;
  starts_at: number;
  ends_at: number;
  new_yuan: number;
  invite_yuan: number;
  new_months: number;
  invite_months: number;
  monthly_limit: number;
  budget_yuan: number;
  models: string;
};
type Overview = {
  config: Config;
  now: number;
  issued: number;
  spent: number;
  registered: number;
  invited: number;
  converted: number;
  total: number;
  signup_total: number;
  vouchers: {
    id: number;
    user_id: number;
    kind: string;
    face: number;
    remaining: number;
    expires_at: number;
    issued_at: number;
    revoked: boolean;
    operator?: number;
    models: string;
  }[];
  signups: {
    id: number;
    user_id: number;
    inviter_id: number;
    registered_at: number;
    new_user_yuan: number;
    inviter_yuan: number;
    result: string;
  }[];
};
const endpoint = '/api/marketing/manage';
const date = (value: number) =>
  value ? new Date((value + 28800) * 1000).toISOString().slice(0, 16) : '';
const stamp = (input: FormDataEntryValue | null) =>
  input ? Date.parse(input + '+08:00') / 1000 : 0;
const yuan = (v: number) =>
  '¥' + (v / 500000).toLocaleString('zh-CN', { maximumFractionDigits: 6 });
function amount(
  name: string,
  label: string,
  value?: number,
  max = 10000,
  min = 1,
) {
  return (
    <label>
      {label}
      <input
        type='number'
        required
        name={name}
        defaultValue={value}
        min={min}
        max={max}
        step='1'
      />
    </label>
  );
}

type ModelOption = { model_name: string; vendor_name?: string };

function ModelPicker({ initial }: { initial: string }) {
  const { t } = useTranslation();
  const saved = Array.from(new Set(initial.split(/[,，\s]+/).filter(Boolean)));
  const [selected, setSelected] = useState(saved);
  const [search, setSearch] = useState('');
  const [onlySelected, setOnlySelected] = useState(false);
  const [catalog, setCatalog] = useState<ModelOption[]>();
  const [failed, setFailed] = useState(false);
  const [retry, setRetry] = useState(0);
  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    // The campaign list is public. The admin client would include private models.
    async function load() {
      try {
        const response = await fetch('/api/model-catalog', {
          credentials: 'omit',
          cache: 'no-store',
          signal,
        });
        if (!response.ok) throw Error();
        const result: { success: boolean; data: ModelOption[] } =
          await response.json();
        if (!result.success || !Array.isArray(result.data)) throw Error();
        if (!signal.aborted) setCatalog(result.data);
      } catch {
        if (!signal.aborted) setFailed(true);
      }
    }
    void load();
    return () => controller.abort();
  }, [retry]);
  const options = new Map<string, string>();
  for (const row of catalog || []) {
    const id = row.model_name?.trim();
    if (id && id.length <= 200 && !/[,，\s*]/.test(id))
      options.set(id, row.vendor_name || '');
  }
  const savedSet = new Set(saved);
  const keyword = search.trim().toLowerCase();
  const ids = onlySelected
    ? selected
    : [
        ...saved,
        ...Array.from(options.keys())
          .filter((id) => !savedSet.has(id))
          .sort(),
      ];
  const shown = ids.filter((id) =>
    (id + ' ' + (options.get(id) || '')).toLowerCase().includes(keyword),
  );
  return (
    <fieldset className='sx-model-picker'>
      <legend>{t('适用模型')}</legend>
      <input type='hidden' name='models' value={selected.join(',')} />
      <div className='sx-model-tools'>
        <input
          type='search'
          aria-label={t('搜索模型或厂商')}
          placeholder={t('搜索模型或厂商')}
          value={search}
          onChange={(e) => setSearch(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === 'Enter') e.preventDefault();
          }}
        />
        <button
          type='button'
          aria-pressed={onlySelected}
          onClick={() => {
            setSearch('');
            setOnlySelected(!onlySelected);
          }}
        >
          {t('仅看已选')}
        </button>
        <span aria-live='polite'>
          {t('已选')} {selected.length} {t('项')}
        </span>
      </div>
      {failed ? (
        <div className='sx-model-note'>
          {t('模型目录加载失败，已保留当前选择')}{' '}
          <button
            type='button'
            onClick={() => {
              setFailed(false);
              setRetry((n) => n + 1);
            }}
          >
            {t('重新加载')}
          </button>
        </div>
      ) : (
        !catalog && <p>{t('正在加载模型目录…')}</p>
      )}
      <div className='sx-model-options'>
        {shown.map((id) => {
          const checked = selected.includes(id);
          return (
            <label key={id} className={checked ? 'sx-picked' : ''}>
              <input
                type='checkbox'
                checked={checked}
                value={id}
                disabled={!checked && selected.length >= 200}
                onChange={() =>
                  setSelected((prev) =>
                    prev.includes(id)
                      ? prev.filter((v) => v !== id)
                      : [...prev, id],
                  )
                }
              />
              <span>{id}</span>
              {catalog && !options.has(id) && (
                <small>{t('不在公开目录')}</small>
              )}
            </label>
          );
        })}
        {catalog && !shown.length && (
          <p>
            {keyword
              ? t('没有匹配的模型')
              : onlySelected
                ? t('尚未选择模型')
                : t('暂无公开模型')}
          </p>
        )}
      </div>
      <div className='sx-model-note'>
        {!selected.length && <b>{t('请至少选择一个适用模型。')}</b>}
        {selected.length >= 200 && <b>{t('最多可选 200 个模型。')}</b>}
        {t('可勾选多个模型。活动开启后，所选模型 ID 将公开展示。')}
      </div>
    </fieldset>
  );
}

export default function Marketing() {
  const { t } = useTranslation();
  const readError = t('读取失败，请刷新重试');
  const [data, setData] = useState<Overview>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [feedback, setFeedback] = useState('');
  const [query, setQuery] = useState({ page: 1, uid: '', refresh: 0 });
  const key = useRef('');
  const [invites, setInvites] = useState(false);
  useEffect(() => {
    let current = true;
    setBusy(true);
    setError('');
    api
      .get(endpoint + '?page=' + query.page + '&uid=' + query.uid)
      .then(({ data: res }) => {
        if (!res.success) throw Error(res.message);
        if (current) setData(res.data);
      })
      .catch(() => {
        if (current) setError(readError);
      })
      .finally(() => {
        if (current) setBusy(false);
      });
    return () => {
      current = false;
    };
  }, [query, readError]);
  async function submit(body: object, confirmText: string) {
    if (busy || !window.confirm(confirmText)) return;
    setBusy(true);
    setError('');
    setFeedback('');
    try {
      const res = await api.post(endpoint, body);
      if (!res.data.success) {
        setError(res.data.message || t('操作失败'));
        return;
      }
      if ('action' in body && body.action === 'issue') key.current = '';
      setFeedback(t('操作成功'));
      setQuery((q) => ({ ...q, refresh: q.refresh + 1 }));
    } catch {
      setError(t('请刷新核对处理结果，再决定是否重试'));
    } finally {
      setBusy(false);
    }
  }
  function save(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    if (!data) return;
    const f = new FormData(e.currentTarget);
    if (!f.get('models')) return setError(t('请至少选择一个适用模型'));
    const config = {
      ...data.config,
      enabled: f.has('enabled'),
      starts_at: stamp(f.get('starts_at')),
      ends_at: stamp(f.get('ends_at')),
      models: String(f.get('models')).trim(),
    };
    for (const k of [
      'new_yuan',
      'invite_yuan',
      'new_months',
      'invite_months',
      'monthly_limit',
      'budget_yuan',
    ] as const)
      config[k] = Number(f.get(k));
    if (config.ends_at && config.ends_at <= config.starts_at)
      return setError(t('结束时间须晚于开始时间'));
    if (
      config.enabled &&
      config.budget_yuan < config.new_yuan + config.invite_yuan * 2
    )
      return setError(t('预算至少应覆盖一组完整奖励'));
    void submit(
      { action: 'save', config },
      config.enabled
        ? t('确认保存并按设定时间发放真实代金券？总预算（元）') +
            config.budget_yuan
        : t('保存设置并停止发券？已发券仍然有效。'),
    );
  }
  function issue(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const f = new FormData(e.currentTarget);
    if (!key.current)
      key.current = Array.from(crypto.getRandomValues(new Uint32Array(4))).join(
        '-',
      );
    const user_id = Number(f.get('user_id')),
      value = Number(f.get('yuan')),
      months = Number(f.get('months'));
    void submit(
      { action: 'issue', reference: key.current, user_id, yuan: value, months },
      t('确认手动发券？') +
        ' UID ' +
        user_id +
        ' · ¥' +
        value +
        ' · ' +
        months +
        t('个月'),
    );
  }
  const c = data?.config;
  const reload = (
    <button
      type='button'
      disabled={busy}
      onClick={() => setQuery((q) => ({ ...q, refresh: q.refresh + 1 }))}
    >
      {t('刷新')}
    </button>
  );
  if (!data || !c)
    return (
      <div className='sx-promo'>
        {error || t('加载中…')}
        {reload}
      </div>
    );
  const open =
    c.enabled &&
    data.now >= c.starts_at &&
    (!c.ends_at || data.now < c.ends_at);
  const page = query.page;
  const total = invites ? data.signup_total : data.total;
  const labels: Record<string, string> = {
    welcome: t('新人礼'),
    inviter: t('邀请奖励'),
    invitee: t('受邀礼'),
    manual: t('手动发放'),
    limit: t('邀请人达上限'),
    budget: t('预算不足'),
    new: t('直接注册'),
    rewarded: t('双方获奖'),
  };
  return (
    <div className='sx-promo' aria-busy={busy}>
      <header>
        <h2>{t('星海同行计划')}</h2>
        <strong>
          {!c.enabled
            ? t('已暂停')
            : !open
              ? t('不在活动期')
              : c.budget_yuan - data.issued / 500000 <
                  c.new_yuan + 2 * c.invite_yuan
                ? t('剩余预算不足一组')
                : t('进行中')}
        </strong>
        {reload}
      </header>
      <section className='sx-grid'>
        {[
          [t('活动注册'), data.registered],
          [t('邀请注册'), data.invited],
          [t('充值人数'), data.converted],
          [t('累计发放'), yuan(data.issued)],
          [t('已抵扣'), yuan(data.spent)],
          [
            t('剩余预算'),
            yuan(Math.max(c.budget_yuan * 500000 - data.issued, 0)),
          ],
        ].map(([name, v]) => (
          <div key={name}>
            {name}
            <h2>{v}</h2>
          </div>
        ))}
      </section>
      <div role='status' className={error ? 'sx-error' : ''}>
        {error || feedback}
      </div>
      <form key={c.revision} onSubmit={save}>
        <header>
          <h3>{t('发放规则')}</h3>
          <label>
            <input type='checkbox' name='enabled' defaultChecked={c.enabled} />{' '}
            {t('开启活动')}
          </label>
        </header>
        <div className='sx-grid'>
          {amount('new_yuan', t('注册礼（元）'), c.new_yuan)}
          {amount('new_months', t('注册礼有效月数'), c.new_months, 36)}
          {amount('invite_yuan', t('邀请双方各得（元）'), c.invite_yuan)}
          {amount('invite_months', t('邀请礼有效月数'), c.invite_months, 36)}
          {amount('monthly_limit', t('每人每月获奖次数上限'), c.monthly_limit)}
          {amount(
            'budget_yuan',
            t('累计发券预算（元）'),
            c.budget_yuan,
            100000000,
            0,
          )}
          <label>
            {t('开始时间（北京时间）')}
            <input
              type='datetime-local'
              name='starts_at'
              defaultValue={date(c.starts_at)}
            />
          </label>
          <label>
            {t('结束时间（北京时间）')}
            <input
              type='datetime-local'
              name='ends_at'
              defaultValue={date(c.ends_at)}
            />
          </label>
        </div>
        <ModelPicker initial={c.models} />
        <footer>
          {t(
            '时间留空表示不设限。受邀新人可叠加两份奖励，邀请人达到上限后仅新人获奖。已发券不受规则变更影响，过期或撤销不返还预算。',
          )}
        </footer>
        <button disabled={busy} className='sx-main'>
          {t('保存规则')}
        </button>
      </form>
      <details>
        <summary>{t('手动发券')}</summary>
        <form
          onSubmit={issue}
          onChange={() => {
            key.current = '';
          }}
        >
          <div className='sx-grid'>
            {amount('user_id', t('用户 ID'), undefined, 2147483647)}
            {amount('yuan', t('面额（元）'), 20)}
            {amount('months', t('有效月数'), 3, 36)}
          </div>
          <button disabled={busy || !open}>{t('确认发放')}</button>{' '}
          {t('仅在活动期内可用，计入活动总预算。')}
        </form>
      </details>
      <section>
        <header>
          <button
            aria-pressed={!invites}
            onClick={() => {
              setInvites(false);
              setQuery({ ...query, page: 1 });
            }}
          >
            {t('发券记录')}
          </button>
          <button
            aria-pressed={invites}
            onClick={() => {
              setInvites(true);
              setQuery({ ...query, page: 1 });
            }}
          >
            {t('注册与邀请')}
          </button>
          <form
            onSubmit={(e) => {
              e.preventDefault();
              setQuery({
                page: 1,
                uid: String(new FormData(e.currentTarget).get('uid')),
                refresh: query.refresh + 1,
              });
            }}
          >
            <input
              name='uid'
              placeholder={t('用户 ID')}
              aria-label={t('用户 ID')}
              type='number'
              min='1'
            />
            <button disabled={busy}>{t('查询')}</button>
          </form>
        </header>
        <div style={{ overflowX: 'auto' }}>
          <table>
            <thead>
              <tr>
                {(invites
                  ? [
                      t('注册时间'),
                      t('新用户 ID'),
                      t('邀请人 ID'),
                      t('新人获得'),
                      t('邀请人获得'),
                      t('结果'),
                    ]
                  : [
                      t('券号'),
                      t('用户 ID'),
                      t('来源'),
                      t('面额 / 剩余'),
                      t('发放时间'),
                      t('到期时间'),
                      t('操作人'),
                      t('状态'),
                    ]
                ).map((v) => (
                  <th key={v}>{v}</th>
                ))}
              </tr>
            </thead>
            <tbody>
              {invites
                ? data.signups.map((r) => (
                    <tr key={r.id}>
                      <td>{date(r.registered_at).replace('T', ' ')}</td>
                      <td>{r.user_id}</td>
                      <td>{r.inviter_id || '—'}</td>
                      <td>¥{r.new_user_yuan}</td>
                      <td>¥{r.inviter_yuan}</td>
                      <td>{labels[r.result]}</td>
                    </tr>
                  ))
                : data.vouchers.map((v) => (
                    <tr key={v.id}>
                      <td>#{v.id}</td>
                      <td>{v.user_id}</td>
                      <td title={v.models}>{labels[v.kind]}</td>
                      <td>
                        {yuan(v.face)} / {yuan(v.remaining)}
                      </td>
                      <td>{date(v.issued_at).replace('T', ' ')}</td>
                      <td>{date(v.expires_at).replace('T', ' ')}</td>
                      <td>{v.operator || t('系统')}</td>
                      <td>
                        {v.revoked ? (
                          t('已撤销')
                        ) : !v.remaining ? (
                          t('已用完')
                        ) : v.expires_at <= data.now ? (
                          t('已过期')
                        ) : (
                          <button
                            disabled={busy}
                            onClick={() =>
                              void submit(
                                { action: 'revoke', id: v.id },
                                t('确认撤销未使用部分？') +
                                  ' #' +
                                  v.id +
                                  ' · ' +
                                  yuan(v.remaining),
                              )
                            }
                          >
                            {t('撤销余券')}
                          </button>
                        )}
                      </td>
                    </tr>
                  ))}
            </tbody>
          </table>
        </div>
        {!total && <footer>{t('暂无记录')}</footer>}
        <header>
          {total} {t('条记录')}
          <button
            disabled={busy || page === 1}
            onClick={() => setQuery({ ...query, page: page - 1 })}
          >
            {t('上一页')}
          </button>
          {page}
          <button
            disabled={busy || page * 20 >= total}
            onClick={() => setQuery({ ...query, page: page + 1 })}
          >
            {t('下一页')}
          </button>
        </header>
      </section>
    </div>
  );
}
