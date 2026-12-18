# ─────────────────────────────────────────────────────────────────────────────
# Lelu injection classifier: an open-weight prompt-injection model served for
# the engine's `http` injection backend. See docs/INJECTION_CLASSIFIER.md.
#
#   docker build -t lelu-classifier classifier/
#
# The default model is Meta's Llama Prompt Guard 2 (22M), as exported to ONNX
# by gravitee-io. It is under the Llama 4 Community License; the image keeps
# its LICENSE and NOTICE in /models/current. Another model (any Hugging Face
# text-classification model):
#
#   docker build --build-arg CLASSIFIER_MODEL=gravitee-io/Llama-Prompt-Guard-2-86M-onnx \
#     -t lelu-classifier classifier/
#
# A gated repo needs a token: add --secret id=hf_token,env=HF_TOKEN. A model
# with no ONNX export (meta-llama/Llama-Prompt-Guard-2-22M itself) is exported
# in the first stage, which installs PyTorch there; the runtime image never
# has it.
# ─────────────────────────────────────────────────────────────────────────────

FROM python:3.12-slim AS model
ARG CLASSIFIER_MODEL=gravitee-io/Llama-Prompt-Guard-2-22M-onnx
WORKDIR /fetch
RUN pip install --no-cache-dir "huggingface_hub==2.8.0"
COPY fetch_model.py .
RUN --mount=type=secret,id=hf_token,required=false \
    export HF_TOKEN_FILE=/run/secrets/hf_token; \
    python fetch_model.py "$CLASSIFIER_MODEL" /models/current; status=$?; \
    if [ "$status" = 3 ]; then \
      pip install --no-cache-dir --index-url https://download.pytorch.org/whl/cpu torch && \
      pip install --no-cache-dir "optimum[onnxruntime]" && \
      python fetch_model.py "$CLASSIFIER_MODEL" /models/current; \
    else exit "$status"; fi

FROM python:3.12-slim
WORKDIR /app
COPY requirements.txt .
RUN pip install --no-cache-dir -r requirements.txt
COPY server.py .
COPY --from=model /models /models
RUN useradd --system --uid 10001 classifier
USER classifier
ENV CLASSIFIER_MODEL_DIR=/models/current CLASSIFIER_PORT=8090
EXPOSE 8090
HEALTHCHECK --interval=30s --timeout=5s --start-period=60s \
  CMD python -c "import urllib.request,sys; sys.exit(urllib.request.urlopen('http://127.0.0.1:8090/healthz', timeout=4).status != 200)"
CMD ["python", "server.py"]
