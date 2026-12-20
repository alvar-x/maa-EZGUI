#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/.."
export PATH="$HOME/.local/bin:$PATH"
python3 - <<'PY'
import json, pathlib
root=pathlib.Path('schemas/tasks')
def check(obj):
    if isinstance(obj,dict):
        assert not set(k.lower() for k in obj).intersection({'javascript','shell','script','command','eval','exec','onclick'})
        for v in obj.values(): check(v)
    elif isinstance(obj,list):
        for v in obj: check(v)
index=json.loads((root/'index.json').read_text())
steps=index['steps']
assert index['schemaVersion']>0 and len(set(steps))==len(steps)
assert set(steps)=={p.stem for p in root.glob('*.json') if p.stem!='index'}
for step in steps:
    item=json.loads((root/(step+'.json')).read_text())
    check(item)
    assert item['id']==step and item['version']>0 and item['label']
    assert item['executor'] in ('maa','system','device')
    assert item['riskLevel'] in ('low','high')
    keys=set()
    for field in item.get('fields',[]):
        assert field['key'] not in keys and field['risk'] in ('low','high')
        keys.add(field['key'])
        assert field['type'] in ('integer','boolean','string','select','multiselect','tags','slider')
        assert 'default' in field
print('Schema checks passed for',len(steps),'definitions')
PY
go test -count=1 ./internal/task ./internal/maa ./internal/acceptance -run 'TestCompiler|TestPlan|TestFrozen|TestCLI|TestGate1'
