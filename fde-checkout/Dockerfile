FROM scratch
COPY --chmod=0555 checkout /checkout
COPY ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
USER 65532:65532
ENTRYPOINT ["/checkout"]
LABEL win.arcbridgefde.shutdown="graceful-v1"
