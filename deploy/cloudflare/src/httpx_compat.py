from httpx import Response


def fix_empty_responses(transport):
    original = transport._js_response_to_python

    def convert(stream, response, timeout, controller):
        # shortcut: Pyodide's httpx transport dereferences null bodies; remove when upstream handles 204/HEAD.
        if not response.body:
            return Response(response.status, headers=dict(response.headers.entries()), content=b'')
        return original(stream, response, timeout, controller)

    transport._js_response_to_python = convert
