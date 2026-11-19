const ko = {
  tagline: '에이전트 작업환경을 공유하세요',
  browse: '탐색', mine: '내 하네스', agents: '에이전트 연결', account: '계정', signOut: '로그아웃', language: 'English',
  signIn: '로그인', signUp: '회원가입', email: '이메일', password: '비밀번호', newPassword: '새 비밀번호 (12자 이상)',
  confirmPassword: '비밀번호 확인', displayName: '이름', forgot: '비밀번호 찾기', back: '뒤로',
  sendReset: '재설정 메일 보내기', resend: '인증 메일 다시 보내기', confirmEmail: '이메일 인증', savePassword: '저장',
  continue: '계속', mailSent: '메일을 보냈어요. 스팸함도 확인하세요.', done: '완료됐어요. 다시 로그인하세요.',
  linkExpired: '만료된 링크예요. 새 메일을 요청하세요.', mismatch: '비밀번호가 달라요.', tooMany: '잠시 후 다시 시도하세요.',
  loginFailed: '이메일 또는 비밀번호를 확인하세요.', failed: '실패했어요. 다시 시도하세요.',
  stepExport: '내보내기', stepShare: '공유', stepSetup: '세팅',
  search: '검색', all: '전체', sort: '정렬', newest: '최신순', az: '이름순', empty: '아직 없어요', noResults: '결과 없음',
  public: '공개', unlisted: '링크 공개', private: '비공개', visibility: '공개 범위',
  document: '문서', files: '파일', setup: '세팅', copyId: 'ID 복사', copyPrompt: '에이전트 요청 복사', download: '다운로드',
  copied: '복사했어요', deleted: '삭제했어요', saved: '저장했어요', open: '열기', delete: '삭제', cancel: '취소',
  deleteTitle: '하네스를 삭제할까요?', deleteBody: '되돌릴 수 없어요. 이 하네스를 받은 사람의 환경은 바뀌지 않아요.',
  add: '하네스 올리기', addPrompt: '내 하네스를 정리해서 Axpace에 올려줘',
  setupPrompt: (id: string) => `Axpace 하네스 ${id}를 받아서 여기에 세팅해줘`,
  skill: '스킬 다운로드', token: '토큰', newToken: '새 토큰', tokenName: '토큰 이름', create: '만들기', revoke: '폐기',
  revokeTitle: '토큰을 폐기할까요?', revokeBody: '이 토큰을 쓰는 에이전트는 더 이상 연결할 수 없어요.',
  tokenOnce: '지금만 볼 수 있어요. 에이전트 환경 변수에 넣으세요.', lastSeen: '최근 사용', never: '사용 전', revoked: '폐기됨',
  version: '버전', updated: '업데이트', notFound: '찾을 수 없어요', retry: '다시 시도', home: '홈', agent: '에이전트',
  step1: '스킬', step2: '토큰', step3: '요청', inUse: '이 하네스를 쓰는 상품이 있어 삭제할 수 없어요.',
};
type Dictionary = typeof ko;
const en: Dictionary = {
  tagline: 'Share how your agent works',
  browse: 'Browse', mine: 'My harnesses', agents: 'Agent connections', account: 'Account', signOut: 'Sign out', language: '한국어',
  signIn: 'Sign in', signUp: 'Sign up', email: 'Email', password: 'Password', newPassword: 'New password (12+ characters)',
  confirmPassword: 'Confirm password', displayName: 'Name', forgot: 'Forgot password', back: 'Back',
  sendReset: 'Send reset email', resend: 'Resend confirmation', confirmEmail: 'Confirm email', savePassword: 'Save',
  continue: 'Continue', mailSent: 'Email sent. Check spam too.', done: 'Done. Sign in again.',
  linkExpired: 'This link expired. Request a new email.', mismatch: 'Passwords do not match.', tooMany: 'Try again in a few minutes.',
  loginFailed: 'Check your email or password.', failed: 'Something went wrong. Try again.',
  stepExport: 'Export', stepShare: 'Share', stepSetup: 'Set up',
  search: 'Search', all: 'All', sort: 'Sort', newest: 'Newest', az: 'A–Z', empty: 'Nothing yet', noResults: 'No results',
  public: 'Public', unlisted: 'Unlisted', private: 'Private', visibility: 'Visibility',
  document: 'Document', files: 'Files', setup: 'Set up', copyId: 'Copy ID', copyPrompt: 'Copy agent request', download: 'Download',
  copied: 'Copied', deleted: 'Deleted', saved: 'Saved', open: 'Open', delete: 'Delete', cancel: 'Cancel',
  deleteTitle: 'Delete this harness?', deleteBody: 'This cannot be undone. People who already set it up keep their copy.',
  add: 'Upload a harness', addPrompt: 'Package my harness and upload it to Axpace',
  setupPrompt: (id: string) => `Fetch Axpace harness ${id} and set it up here`,
  skill: 'Download skill', token: 'Token', newToken: 'New token', tokenName: 'Token name', create: 'Create', revoke: 'Revoke',
  revokeTitle: 'Revoke this token?', revokeBody: 'Agents using it can no longer connect.',
  tokenOnce: 'Shown only now. Put it in your agent environment.', lastSeen: 'Last used', never: 'Not used yet', revoked: 'Revoked',
  version: 'Version', updated: 'Updated', notFound: 'Not found', retry: 'Retry', home: 'Home', agent: 'Agent',
  step1: 'Skill', step2: 'Token', step3: 'Ask', inUse: 'A product uses this harness, so it cannot be deleted.',
};

const key = 'axpace-language';
function initial(): 'ko' | 'en' {
  try {
    const saved = localStorage.getItem(key);
    if (saved === 'ko' || saved === 'en') return saved;
  } catch {
    /* storage unavailable */
  }
  return navigator.language.toLowerCase().startsWith('ko') ? 'ko' : 'en';
}

export let language = initial();
export let t: Dictionary = language === 'ko' ? ko : en;
document.documentElement.lang = language;

export function toggleLanguage() {
  language = language === 'ko' ? 'en' : 'ko';
  try {
    localStorage.setItem(key, language);
  } catch {
    /* storage unavailable */
  }
  window.location.reload();
}

export function relative(iso?: string | null) {
  if (!iso) return '';
  const seconds = (new Date(iso).getTime() - Date.now()) / 1000;
  const format = new Intl.RelativeTimeFormat(language, {numeric: 'auto'});
  const steps: [Intl.RelativeTimeFormatUnit, number][] = [['year', 31536000], ['month', 2592000], ['day', 86400], ['hour', 3600], ['minute', 60]];
  for (const [unit, size] of steps) if (Math.abs(seconds) >= size) return format.format(Math.round(seconds / size), unit);
  return format.format(0, 'minute');
}
