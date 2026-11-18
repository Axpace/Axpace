import React from 'react';
import ReactDOM from 'react-dom/client';
import App from './App';
import { invoke, isTauri } from '@tauri-apps/api/core';
import { configureClient } from '../../../frontend/src/client';
import { nativeClient } from './client';
import '../../../frontend/src/styles.css';

const root = ReactDOM.createRoot(document.getElementById('root')!);
async function start() {
  const platform = isTauri() ? await invoke<string>('platform') : 'browser';
  if (isTauri()) configureClient(nativeClient);
  root.render(<React.StrictMode><App platform={platform} /></React.StrictMode>);
}
void start().catch(() => root.render(<main className="boot" role="alert">앱을 시작하지 못했습니다. 앱을 다시 열어주세요.</main>));
