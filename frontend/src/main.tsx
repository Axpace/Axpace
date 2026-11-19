import '@astryxdesign/core/reset.css';
import '@astryxdesign/core/astryx.css';
import {StrictMode} from 'react';
import {createRoot} from 'react-dom/client';
import {Theme} from '@astryxdesign/core/theme';
import {LinkProvider} from '@astryxdesign/core/Link';
import {ToastViewport} from '@astryxdesign/core/Toast';
import {InternationalizationProvider} from '@astryxdesign/core/i18n';
import koKR from '@astryxdesign/core/locales/ko-KR.generated.js';
import {themes, defaultThemeSlug} from './astryx-themes';
import {language} from './lib/i18n';
import {AuthProvider} from './lib/auth';
import {RouterLink} from './lib/router';
import {App} from './App';
import {ErrorBoundary} from './components/ErrorBoundary';

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <Theme theme={themes[defaultThemeSlug]}>
      <InternationalizationProvider locale={language === 'ko' ? 'ko-KR' : 'en'} messages={{'ko-KR': koKR}}>
      <LinkProvider component={RouterLink}>
        <ToastViewport position="bottomEnd" maxVisible={3}>
          <ErrorBoundary>
            <AuthProvider>
              <App />
            </AuthProvider>
          </ErrorBoundary>
        </ToastViewport>
      </LinkProvider>
      </InternationalizationProvider>
    </Theme>
  </StrictMode>,
);
