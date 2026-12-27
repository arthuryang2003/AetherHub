'use client';

import {useEffect, useMemo, useState} from 'react';
import {modelServiceApi, type ModelServiceListing, type PlatformCatalogListing} from './model-service-client';
import {formatMinorRate} from './model-service-policy';
import {allChatModelChoices, chatModelChoices, type Assistant, type ChatModelChoice} from './v2-chat-policy';

type Catalog = {personal?: ModelServiceListing; platform?: PlatformCatalogListing};

export function useChatModelCatalog(assistant?: Assistant) {
  const [catalog, setCatalog] = useState<Catalog>();
  const [revision, setRevision] = useState(0);
  useEffect(() => {
    const op = new AbortController();
    void Promise.allSettled([
      modelServiceApi.list('personal', op.signal),
      modelServiceApi.platformCatalog(op.signal),
    ]).then(([personal, platform]) => {
      if (!op.signal.aborted) setCatalog({
        personal: personal.status === 'fulfilled' ? personal.value : undefined,
        platform: platform.status === 'fulfilled' ? platform.value : undefined,
      });
    });
    return () => op.abort();
  }, [revision]);

  // The console remounts on account changes. Never infer a provider from a display name.
  const grouped = useMemo(() => assistant
    ? chatModelChoices(catalog?.personal, catalog?.platform, assistant)
    : allChatModelChoices(catalog?.personal, catalog?.platform), [catalog, assistant]);
  const allChoices = useMemo(() => [...grouped.personal, ...grouped.platform], [grouped]);
  const modelsError = !catalog ? '' : !catalog.personal && !catalog.platform ? '模型目录读取失败，请刷新重试。'
    : !catalog.personal ? '个人模型暂时无法读取，请刷新重试。'
    : !catalog.platform ? '平台模型暂时无法读取，请刷新重试。' : '';
  return {grouped, allChoices, modelsLoaded: !!catalog, modelsError, refreshModels: () => setRevision(v => v + 1)};
}

export function modelCost(choice: ChatModelChoice) {
  if (choice.scope === 'personal') return choice.serviceName + ' · 平台 0 积分';
  return '输入 ' + formatMinorRate(choice.pricing.input_minor_per_1k) + ' · 输出 ' + formatMinorRate(choice.pricing.output_minor_per_1k);
}

export function ModelOptions({grouped}: {grouped: ReturnType<typeof allChatModelChoices>}) {
  return <>
    {grouped.personal.length > 0 && <optgroup label="个人模型 · 自备 Key">
      {grouped.personal.map(item => <option key={item.key} value={item.key}>{item.modelName}（{modelCost(item)}）</option>)}
    </optgroup>}
    {grouped.platform.length > 0 && <optgroup label="平台模型 · 按 Token 计费">
      {grouped.platform.map(item => <option key={item.key} value={item.key}>{item.name}（{modelCost(item)}）</option>)}
    </optgroup>}
  </>;
}
