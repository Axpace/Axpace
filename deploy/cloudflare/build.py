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
buffer = io.BytesIO()
with zipfile.ZipFile(buffer, 'w', zipfile.ZIP_DEFLATED) as archive:
    for path in sorted((ROOT / 'skills' / 'axpace-connect').rglob('*')):
        relative = path.relative_to(ROOT / 'skills')
        if path.is_file() and not any(p.startswith('.') or p == '__pycache__' for p in relative.parts):
            archive.writestr(str(relative), path.read_bytes())
(HERE / 'src' / 'connect_archive.py').write_text('ARCHIVE = ' + repr(buffer.getvalue()) + '\n')
