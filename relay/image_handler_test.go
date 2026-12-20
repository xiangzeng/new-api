package relay

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestImageRelayResolutionDefaults(t *testing.T) {
	for _, tc := range []struct {
		name, path, model, size, want string
		upload                        bool
	}{
		{"generation", "/v1/images/generations", "gpt-image-2-2k", "", "2048x2048", false},
		{"json edit", "/v1/images/edits", "gpt-image-2.5-ext-4k", "", "3840x2160", false},
		{"upload", "/v1/images/edits", "gpt-image-2.5-ext-2k", "", "2048x2048", true},
		{"blank upload size", "/v1/images/edits", "gpt-image-2-4k", "  ", "3840x2160", true},
		{"explicit portrait", "/v1/images/edits", "gpt-image-2-2k", "1152x2048", "1152x2048", true},
		{"explicit auto", "/v1/images/generations", "gpt-image-2.5-ext-4k", "auto", "auto", false},
		{"other model", "/v1/images/edits", "gpt-image-2", "", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.upload {
					if assert.NoError(t, r.ParseMultipartForm(1<<20)) {
						assert.Len(t, r.MultipartForm.File["image"], 1)
						if tc.want == "" {
							assert.NotContains(t, r.PostForm, "size")
						} else {
							assert.Equal(t, []string{tc.want}, r.PostForm["size"])
						}
					}
				} else {
					var data map[string]any
					assert.NoError(t, common.DecodeJson(r.Body, &data))
					assert.Equal(t, tc.want, data["size"])
				}
				// Stop before billing; only the outbound request is under test.
				w.WriteHeader(http.StatusUnprocessableEntity)
			}))
			defer upstream.Close()
			fields := map[string]string{"model": tc.model, "prompt": "a circle"}
			if tc.size != "" {
				fields["size"] = tc.size
			}
			var body bytes.Buffer
			contentType := "application/json"
			if tc.upload {
				writer := multipart.NewWriter(&body)
				for k, v := range fields {
					require.NoError(t, writer.WriteField(k, v))
				}
				_, err := writer.CreateFormFile("image", "input.png")
				require.NoError(t, err)
				require.NoError(t, writer.Close())
				contentType = writer.FormDataContentType()
			} else {
				data, err := common.Marshal(fields)
				require.NoError(t, err)
				body.Write(data)
			}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, tc.path, &body)
			c.Request.Header.Set("Content-Type", contentType)
			common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeOpenAI)
			common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, upstream.URL)
			common.SetContextKey(c, constant.ContextKeyOriginalModel, tc.model)
			mode := relayconstant.Path2RelayMode(tc.path)
			request, err := helper.GetAndValidOpenAIImageRequest(c, mode)
			require.NoError(t, err)
			relayErr := ImageHelper(c, &relaycommon.RelayInfo{Request: request, RelayMode: mode, RequestURLPath: tc.path, OriginModelName: tc.model})
			require.NotNil(t, relayErr)
			require.Equal(t, http.StatusUnprocessableEntity, relayErr.StatusCode, relayErr.Error())
		})
	}
}
