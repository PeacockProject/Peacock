"""Run python export.py to publish the Blender rig to both local frontends."""
from pathlib import Path
from subprocess import run
from tempfile import TemporaryDirectory

here = Path(__file__).resolve().parent
apps = [here.parent / 'frontend', here.parents[3] / 'installer-web']

if __name__ == '__main__':
    with TemporaryDirectory() as temp:
        run(['blender', '-b', str(here / 'Waddle-Actions.blend'), '--python-exit-code', '1',
             '-P', str(here / 'export_model.py'), '--', temp], check=True)
        for name in ('waddle.glb', 'waddleActions.json'):
            data = (Path(temp) / name).read_bytes()
            for app in apps:
                if (app / 'src/motion').is_dir():
                    (app / 'src/motion' / name).write_bytes(data)
