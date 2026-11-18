import { MemoryRouter } from 'react-router-dom';
import { invoke } from '@tauri-apps/api/core';
import { AppContent } from '../../../frontend/src/App';
import LocalAgent from './LocalAgent';
import './local-agent.css';

export default function App({ platform }: { platform: string }) {
  return <MemoryRouter><AppContent
    nativeTools={platform === 'browser' ? undefined : {
      title: platform === 'android' ? { ko: 'PC 연결', en: 'Connected PCs' } : { ko: '로컬 Codex', en: 'Local Codex' },
      content: <LocalAgent platform={platform} />,
    }}
    onSignOut={async () => { if (platform !== 'browser') await invoke('clear_cloud_session'); }}
  /></MemoryRouter>;
}
