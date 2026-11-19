"""Package the existing API without copying local configuration or credentials."""
from pathlib import Path
import io
import shutil
import zipfile

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[1]
target = HERE / 'src' / 'axpace'
if target.exists(): shutil.rmtree(target)
shutil.copytree(ROOT / 'backend' / 'axpace', target, ignore=shutil.ignore_patterns('__pycache__', '*.pyc'))
import ast, re
# Read the skill list without importing backend dependencies into the build interpreter.
SKILLS = ast.literal_eval(re.search(r'^SKILLS = (.+)$', (ROOT / 'backend/axpace/config.py').read_text(), re.M)[1])
archives = {}
for name in SKILLS:
    buffer = io.BytesIO()
    with zipfile.ZipFile(buffer, 'w', zipfile.ZIP_DEFLATED) as archive:
        for path in sorted((ROOT / 'skills' / name).rglob('*')):
            relative = path.relative_to(ROOT / 'skills')
            if path.is_file() and not any(p.startswith('.') or p == '__pycache__' for p in relative.parts):
                archive.writestr(str(relative), path.read_bytes())
    archives[name] = buffer.getvalue()
(HERE / 'src' / 'connect_archive.py').write_text('ARCHIVES = ' + repr(archives) + '\n')
